package a10capstone

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"runtime"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRuntime_ChaosConvergenceWithMidRunPartitionHeal(t *testing.T) {
	const totalOrders = 40
	orders := make([]string, totalOrders)
	for i := range totalOrders {
		orders[i] = fmt.Sprintf("ord-%03d", totalOrders-i)
	}

	var logBuf bytes.Buffer
	logger := NewRedactingLogger(&logBuf)
	parent := TraceContext{
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:  "00f067aa0ba902b7",
		Sampled: true,
	}
	ctx, cancel := context.WithTimeout(WithTrace(context.Background(), parent), 5*time.Second)
	defer cancel()

	transport := NewChaosTransport(ChaosConfig{
		DropRate:      0.25,
		DuplicateRate: 0.40,
		Reorder:       true,
		Seed:          20261130,
	})

	// Induce a real mid-run network partition and heal it cleanly.
	transport.SetPartitioned(true)
	var healerWG sync.WaitGroup
	healerWG.Go(func() {
		timer := time.NewTimer(8 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			transport.SetPartitioned(false)
		case <-ctx.Done():
			transport.SetPartitioned(false)
		}
	})

	rng := rand.New(rand.NewPCG(2026, 1130))
	delivered, attempts, err := RunOrderPulsePipeline(ctx, orders, transport, logger, rng)
	healerWG.Wait()
	if err != nil {
		t.Fatalf("chaos pipeline with mid-run partition heal failed: %v", err)
	}

	want := slices.Clone(orders)
	slices.Sort(want)
	if !slices.Equal(delivered, want) {
		t.Fatalf("chaos convergence mismatch: got %d orders (%v), want %d unique sorted orders", len(delivered), delivered, len(want))
	}
	if attempts <= totalOrders {
		t.Fatalf("expected retries under DropRate=0.25 + partition, got attempts=%d for %d orders", attempts, totalOrders)
	}
}

func TestRuntime_StructuredSlogTraceCorrelationAndRedaction(t *testing.T) {
	var logBuf bytes.Buffer
	logger := NewRedactingLogger(&logBuf)

	parent := TraceContext{
		TraceID: "0af7651916cd43dd8448eb211c80319c",
		SpanID:  "b7ad6b7169203331",
		Sampled: true,
	}
	ctx := WithTrace(context.Background(), parent)

	sensitiveValues := []string{
		"Bearer op_secret_bearer_token_4040",
		"api_key_live_987654321",
		"super_secret_hmac_key_abc",
		"db_password_never_emit",
	}

	// Emit logs from pipeline, incident processor, and direct sensitive attribute calls.
	transport := NewChaosTransport(ChaosConfig{DropRate: 0.2, DuplicateRate: 0.4, Reorder: true, Seed: 77})
	rng := rand.New(rand.NewPCG(77, 88))
	if _, _, err := RunOrderPulsePipeline(ctx, []string{"ord-a", "ord-b", "ord-c"}, transport, logger, rng); err != nil {
		t.Fatalf("RunOrderPulsePipeline error: %v", err)
	}

	proc := NewIncidentProcessor(logger, rng)
	out, _, err := proc.ProcessAndSerialize(ctx, []IncidentRecord{
		{
			OrderID:     "ord-a",
			TenantID:    "tenant-1",
			Traceparent: parent.String(),
			AuthHeader:  sensitiveValues[0],
			Payload:     "rca-event",
		},
	})
	if err != nil {
		t.Fatalf("ProcessAndSerialize error: %v", err)
	}

	LogSpan(ctx, logger, "gateway_secrets_audit",
		"X_API_KEY", sensitiveValues[1],
		"WebhookSecret", sensitiveValues[2],
		"database_password", sensitiveValues[3],
		"Authorization", sensitiveValues[0],
	)

	rawLogs := logBuf.String()
	for _, secret := range sensitiveValues {
		if strings.Contains(rawLogs, secret) {
			t.Fatalf("structured slog stream leaked sensitive value %q:\n%s", secret, rawLogs)
		}
		if strings.Contains(out, secret) {
			t.Fatalf("serialized output leaked sensitive value %q:\n%s", secret, out)
		}
	}

	lines := strings.Split(strings.TrimSpace(rawLogs), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected >= 3 structured JSON log lines, got %d", len(lines))
	}
	for i, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %d is not valid JSON: %v (line=%q)", i, err, line)
		}
		traceID, _ := entry["trace_id"].(string)
		spanID, _ := entry["span_id"].(string)
		if traceID != parent.TraceID {
			t.Fatalf("log line %d trace_id = %q, want %q", i, traceID, parent.TraceID)
		}
		if len(spanID) != 16 || spanID == "0000000000000000" {
			t.Fatalf("log line %d invalid span_id = %q", i, spanID)
		}
	}
}

func TestRuntime_ProcessAndSerializeAllocationBudget(t *testing.T) {
	buildRecords := func(n int) []IncidentRecord {
		recs := make([]IncidentRecord, n)
		for i := range n {
			recs[i] = IncidentRecord{
				OrderID:     fmt.Sprintf("ord-%04d", i),
				TenantID:    "tenant-perf",
				Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
				AuthHeader:  "Bearer perf_secret_never_serialize",
				Payload:     "order-fulfillment-payload-steady-state",
			}
		}
		return recs
	}

	// 1. Direct testing.AllocsPerRun check on 200 records (no O(N^2) string concat blowup).
	recs200 := buildRecords(200)
	ctx := context.Background()
	proc := NewIncidentProcessor(nil, rand.New(rand.NewPCG(1, 2)))

	allocs200 := testing.AllocsPerRun(20, func() {
		out, traces, err := proc.ProcessAndSerialize(ctx, recs200)
		if err != nil {
			t.Fatalf("ProcessAndSerialize failed: %v", err)
		}
		if len(traces) != 200 || len(out) == 0 {
			t.Fatalf("unexpected output size: traces=%d bytes=%d", len(traces), len(out))
		}
	})

	// Pre-sized strings.Builder + direct/encoder serialization stays well under 1400 allocs
	// for 200 records even under Go's -race detector (~205 normal / ~913 under -race),
	// whereas naive O(N^2) string concatenation + map[string]string marshaling allocates
	// 5,000+ objects and megabytes of heap (also caught by the scaling ratio check below).
	const maxAllocsFor200 = 1400.0
	if allocs200 > maxAllocsFor200 {
		t.Fatalf("ProcessAndSerialize(200 records) allocated %.1f allocs/run, exceeds budget %.0f (remove O(N^2) string concatenation / per-record map allocations)", allocs200, maxAllocsFor200)
	}

	// 2. Linear vs quadratic byte-allocation scaling check (N=50 vs N=400 = 8x records):
	// Linear strings.Builder scales ~8x; O(N^2) string concatenation scales ~50-64x!
	recs50 := buildRecords(50)
	recs400 := buildRecords(400)

	bench50 := testing.Benchmark(func(b *testing.B) {
		p := NewIncidentProcessor(nil, rand.New(rand.NewPCG(3, 4)))
		b.ResetTimer()
		for range b.N {
			if _, _, err := p.ProcessAndSerialize(ctx, recs50); err != nil {
				b.Fatal(err)
			}
		}
	})
	bench400 := testing.Benchmark(func(b *testing.B) {
		p := NewIncidentProcessor(nil, rand.New(rand.NewPCG(3, 4)))
		b.ResetTimer()
		for range b.N {
			if _, _, err := p.ProcessAndSerialize(ctx, recs400); err != nil {
				b.Fatal(err)
			}
		}
	})

	bytes50 := max(bench50.AllocedBytesPerOp(), 1)
	bytes400 := bench400.AllocedBytesPerOp()
	ratio := float64(bytes400) / float64(bytes50)
	if ratio > 16.0 {
		t.Fatalf("ProcessAndSerialize memory scaled super-linearly (50 recs=%d B/op, 400 recs=%d B/op, ratio=%.2fx > 16x — suspected O(N^2) string concatenation)", bytes50, bytes400, ratio)
	}
}

func TestRuntime_ZeroGoroutineLeaks(t *testing.T) {
	prof := pprof.Lookup("goroutineleak")
	if prof == nil {
		t.Fatalf("Go 1.27 goroutineleak pprof profile is unavailable")
	}

	// Exercise both normal chaos convergence AND canceled-mid-partition abort.
	rng := rand.New(rand.NewPCG(55, 66))
	transport := NewChaosTransport(ChaosConfig{DropRate: 0.25, DuplicateRate: 0.35, Reorder: true, Seed: 55})
	if _, _, err := RunOrderPulsePipeline(context.Background(), []string{"o1", "o2", "o3", "o4"}, transport, nil, rng); err != nil {
		t.Fatalf("pipeline run error: %v", err)
	}

	partTransport := NewChaosTransport(ChaosConfig{Seed: 56})
	partTransport.SetPartitioned(true)
	cancelCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	_, _, _ = RunOrderPulsePipeline(cancelCtx, []string{"o-blocked"}, partTransport, nil, rng)
	cancel()

	// Allow GC to run so Go 1.27's goroutineleak detector can identify any unreachable blocked goroutines.
	runtime.GC()
	runtime.GC()

	if leaked := prof.Count(); leaked != 0 {
		var buf bytes.Buffer
		_ = prof.WriteTo(&buf, 1)
		t.Fatalf("detected %d leaked goroutine(s) via Go 1.27 goroutineleak profile:\n%s", leaked, buf.String())
	}
}
