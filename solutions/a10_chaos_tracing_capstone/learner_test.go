package a10capstone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestParseTraceparentRejectsAllZeroTraceIDAndBadVersion(t *testing.T) {
	t.Parallel()

	bad := []string{
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01",
		"ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
		"00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01",
	}
	for _, h := range bad {
		if _, err := ParseTraceparent(h); !errors.Is(err, ErrInvalidTraceparent) {
			t.Fatalf("ParseTraceparent(%q) = %v, want ErrInvalidTraceparent", h, err)
		}
	}

	good := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	tc, err := ParseTraceparent(good)
	if err != nil || tc.String() != good {
		t.Fatalf("ParseTraceparent(good) = (%+v, %v), str=%q", tc, err, tc.String())
	}
}

func TestRedactingLoggerMasksAPIKeyAndAuthorizationCaseInsensitively(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := NewRedactingLogger(&buf)
	tc := TraceContext{
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:  "00f067aa0ba902b7",
		Sampled: true,
	}
	ctx := WithTrace(context.Background(), tc)

	LogSpan(
		ctx,
		logger,
		"auth_check",
		"api_key", "op_live_key_1",
		"X_API_KEY", "op_live_key_2",
		"Authorization", "Bearer raw_token_3",
		"client_secret", "sec_4",
		"order_id", "ord-88",
	)

	raw := buf.String()
	for _, secret := range []string{"op_live_key_1", "op_live_key_2", "raw_token_3", "sec_4"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("redacting logger leaked %q in %s", secret, raw)
		}
	}

	var entry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &entry); err != nil {
		t.Fatalf("invalid JSON log: %v", err)
	}
	for _, k := range []string{"api_key", "X_API_KEY", "Authorization", "client_secret"} {
		if entry[k] != "[REDACTED]" {
			t.Fatalf("key %q = %v, want [REDACTED]", k, entry[k])
		}
	}
	if entry["order_id"] != "ord-88" {
		t.Fatalf("order_id = %v, want ord-88", entry["order_id"])
	}
}

func TestChaosTransportBlocksTrafficWhilePartitioned(t *testing.T) {
	t.Parallel()

	tr := NewChaosTransport(ChaosConfig{Seed: 42})
	tr.SetPartitioned(true)

	out, err := tr.Send(Envelope{EventID: "evt-1", OrderID: "ord-1"})
	if !errors.Is(err, ErrNetworkPartitioned) || len(out) != 0 {
		t.Fatalf("Send while partitioned = (%v, %v), want ErrNetworkPartitioned", out, err)
	}

	tr.SetPartitioned(false)
	out, err = tr.Send(Envelope{EventID: "evt-1", OrderID: "ord-1"})
	if err != nil || len(out) != 1 || out[0].OrderID != "ord-1" {
		t.Fatalf("Send after heal = (%v, %v), want ord-1", out, err)
	}
}

func TestOrderPulsePipelineDeduplicatesUnderDuplicatesAndReordering(t *testing.T) {
	t.Parallel()

	tr := NewChaosTransport(ChaosConfig{
		DropRate:      0.20,
		DuplicateRate: 1.00,
		Reorder:       true,
		Seed:          123,
	})
	rng := rand.New(rand.NewPCG(1, 2))
	orders := []string{"ord-c", "ord-a", "ord-b", "ord-d"}

	delivered, attempts, err := RunOrderPulsePipeline(context.Background(), orders, tr, nil, rng)
	if err != nil {
		t.Fatalf("RunOrderPulsePipeline failed: %v", err)
	}
	want := []string{"ord-a", "ord-b", "ord-c", "ord-d"}
	if !slices.Equal(delivered, want) {
		t.Fatalf("delivered = %v, want unique sorted %v", delivered, want)
	}
	if attempts < len(orders) {
		t.Fatalf("attempts = %d, want >= %d", attempts, len(orders))
	}
}

func TestIncidentProcessorPreservesTraceRedactsAuthAndRespectsCtx(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	proc := NewIncidentProcessor(NewRedactingLogger(&logBuf), rand.New(rand.NewPCG(7, 8)))
	parentTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	secret := "Bearer must_never_appear_anywhere"

	out, traces, err := proc.ProcessAndSerialize(context.Background(), []IncidentRecord{
		{
			OrderID:     "ord-500",
			TenantID:    "tenant-z",
			Traceparent: parentTP,
			AuthHeader:  secret,
			Payload:     "ok",
		},
	})
	if err != nil {
		t.Fatalf("ProcessAndSerialize failed: %v", err)
	}
	if len(traces) != 1 || traces[0].TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("traces = %+v, want preserved TraceID", traces)
	}
	if strings.Contains(out, secret) || strings.Contains(logBuf.String(), secret) {
		t.Fatalf("ProcessAndSerialize leaked raw AuthHeader")
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := proc.ProcessAndSerialize(canceled, []IncidentRecord{{OrderID: "x", Traceparent: parentTP}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
	}
}
