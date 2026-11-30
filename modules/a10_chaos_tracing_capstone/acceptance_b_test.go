package a10capstone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestAcceptanceB_PropagatesTraceIDAndRejectsInvalidTraceparent(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := NewRedactingLogger(&logBuf)
	rng := rand.New(rand.NewPCG(11, 22))
	proc := NewIncidentProcessor(logger, rng)

	parent1 := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	parent2 := "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-00"

	records := []IncidentRecord{
		{
			OrderID:     "ord-100",
			TenantID:    "tenant-a",
			Traceparent: parent1,
			AuthHeader:  "Bearer secret_tok_alpha_111",
			Payload:     "retry-storm",
		},
		{
			OrderID:     "ord-200",
			TenantID:    "tenant-b",
			Traceparent: parent2,
			AuthHeader:  "Bearer secret_tok_beta_222",
			Payload:     "partition-healed",
		},
	}

	out, traces, err := proc.ProcessAndSerialize(context.Background(), records)
	if err != nil {
		t.Fatalf("ProcessAndSerialize(valid) error: %v", err)
	}
	if len(traces) != 2 {
		t.Fatalf("len(traces) = %d, want 2", len(traces))
	}
	if traces[0].TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || traces[0].SpanID == "00f067aa0ba902b7" || !traces[0].Sampled {
		t.Fatalf("traces[0] = %+v, want preserved TraceID + fresh SpanID + Sampled=true", traces[0])
	}
	if traces[1].TraceID != "0af7651916cd43dd8448eb211c80319c" || traces[1].SpanID == "b7ad6b7169203331" || traces[1].Sampled {
		t.Fatalf("traces[1] = %+v, want preserved TraceID + fresh SpanID + Sampled=false", traces[1])
	}

	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("JSONL line count = %d, want 2", len(lines))
	}
	for i, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("JSONL line %d invalid JSON: %v (line=%q)", i, err, line)
		}
		if m["trace_id"] != traces[i].TraceID || m["span_id"] != traces[i].SpanID {
			t.Fatalf("JSONL line %d trace mismatch: got %v want %+v", i, m, traces[i])
		}
		if m["order_id"] != records[i].OrderID || m["tenant_id"] != records[i].TenantID {
			t.Fatalf("JSONL line %d metadata mismatch: %v", i, m)
		}
	}

	// Invalid traceparent must fail cleanly with ErrInvalidTraceparent.
	_, _, err = proc.ProcessAndSerialize(context.Background(), []IncidentRecord{
		{OrderID: "ord-bad", TenantID: "tenant-a", Traceparent: "ff-00000000000000000000000000000000-0000000000000000-01"},
	})
	if !errors.Is(err, ErrInvalidTraceparent) {
		t.Fatalf("ProcessAndSerialize(invalid traceparent) err = %v, want ErrInvalidTraceparent", err)
	}
}

func TestAcceptanceB_NoAuthHeaderLeakInLogsOrOutput(t *testing.T) {
	t.Parallel()

	secretAuth := "Bearer op_prod_ultra_secret_credential_998877"
	parentTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	rec := []IncidentRecord{
		{
			OrderID:     "ord-sec",
			TenantID:    "tenant-sec",
			Traceparent: parentTP,
			AuthHeader:  secretAuth,
			Payload:     "safe-payload",
		},
	}

	// Verify BOTH with a redacting logger AND with a plain JSON logger.
	for _, tc := range []struct {
		name      string
		newLogger func(*bytes.Buffer) *slog.Logger
	}{
		{name: "redacting_logger", newLogger: func(b *bytes.Buffer) *slog.Logger { return NewRedactingLogger(b) }},
		{name: "plain_json_logger", newLogger: func(b *bytes.Buffer) *slog.Logger { return slog.New(slog.NewJSONHandler(b, nil)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			proc := NewIncidentProcessor(tc.newLogger(&logBuf), rand.New(rand.NewPCG(3, 5)))
			out, _, err := proc.ProcessAndSerialize(context.Background(), rec)
			if err != nil {
				t.Fatalf("ProcessAndSerialize error: %v", err)
			}
			if strings.Contains(out, secretAuth) {
				t.Fatalf("serialized JSONL leaked raw AuthHeader: %s", out)
			}
			if strings.Contains(logBuf.String(), secretAuth) {
				t.Fatalf("structured logs leaked raw AuthHeader: %s", logBuf.String())
			}
		})
	}
}

func TestAcceptanceB_RespectsContextCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	proc := NewIncidentProcessor(nil, rand.New(rand.NewPCG(9, 10)))
	out, traces, err := proc.ProcessAndSerialize(ctx, []IncidentRecord{
		{
			OrderID:     "ord-cancel",
			TenantID:    "tenant-c",
			Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			Payload:     "should-not-run",
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ProcessAndSerialize(canceled ctx) err = %v, want context.Canceled", err)
	}
	if out != "" || len(traces) != 0 {
		t.Fatalf("ProcessAndSerialize(canceled ctx) returned partial output (%q, %d traces)", out, len(traces))
	}
}
