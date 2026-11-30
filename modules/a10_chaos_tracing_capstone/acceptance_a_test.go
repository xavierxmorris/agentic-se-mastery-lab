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
	"time"
)

func TestAcceptanceA_ParseTraceparentAndChildSpan(t *testing.T) {
	t.Parallel()

	valid := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	tc, err := ParseTraceparent(valid)
	if err != nil {
		t.Fatalf("ParseTraceparent(valid) unexpected error: %v", err)
	}
	if tc.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || tc.SpanID != "00f067aa0ba902b7" || !tc.Sampled {
		t.Fatalf("ParseTraceparent(valid) = %+v", tc)
	}
	if got := tc.String(); got != valid {
		t.Fatalf("TraceContext.String() = %q, want %q", got, valid)
	}

	unsampled := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00"
	tcUnsampled, err := ParseTraceparent(unsampled)
	if err != nil || tcUnsampled.Sampled || tcUnsampled.String() != unsampled {
		t.Fatalf("ParseTraceparent(unsampled) = (%+v, %v), str=%q", tcUnsampled, err, tcUnsampled.String())
	}

	badHeaders := []string{
		"",
		"ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
		"00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00F067AA0BA902B7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e473-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-0",
		"00-zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz-00f067aa0ba902b7-01",
		" 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01 ",
	}
	for _, h := range badHeaders {
		if _, err := ParseTraceparent(h); !errors.Is(err, ErrInvalidTraceparent) {
			t.Fatalf("ParseTraceparent(%q) = %v, want ErrInvalidTraceparent", h, err)
		}
	}

	rng := rand.New(rand.NewPCG(7, 13))
	child := tc.NewChildSpan(rng)
	if child.TraceID != tc.TraceID {
		t.Fatalf("NewChildSpan changed TraceID: got %q want %q", child.TraceID, tc.TraceID)
	}
	if child.Sampled != tc.Sampled {
		t.Fatalf("NewChildSpan changed Sampled: got %v want %v", child.Sampled, tc.Sampled)
	}
	if child.SpanID == tc.SpanID || child.SpanID == "0000000000000000" {
		t.Fatalf("NewChildSpan invalid SpanID: %q", child.SpanID)
	}
	if _, err := ParseTraceparent(child.String()); err != nil {
		t.Fatalf("child.String() produced invalid traceparent %q: %v", child.String(), err)
	}

	ctx := WithTrace(context.Background(), child)
	extracted, ok := TraceFromContext(ctx)
	if !ok || extracted != child {
		t.Fatalf("TraceFromContext() = (%+v, %v), want (%+v, true)", extracted, ok, child)
	}
	if _, ok := TraceFromContext(context.Background()); ok {
		t.Fatalf("TraceFromContext(empty) returned ok=true, want false")
	}
}

func TestAcceptanceA_RedactingLoggerAndLogSpan(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := NewRedactingLogger(&buf)

	tc := TraceContext{
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:  "00f067aa0ba902b7",
		Sampled: true,
	}
	ctx := WithTrace(context.Background(), tc)

	secrets := []string{
		"s3cr3t-value",
		"tok-998877",
		"hunter2-pass",
		"Bearer live-auth-xyz",
		"op_live_api_key_555",
	}

	LogSpan(
		ctx,
		logger,
		"order_checked",
		"order_id", "ord-77",
		"webhook_secret", secrets[0],
		"AccessToken", secrets[1],
		"DB_PASSWORD", secrets[2],
		"Authorization", secrets[3],
		"X_API_KEY", secrets[4],
	)

	raw := buf.String()
	for _, s := range secrets {
		if strings.Contains(raw, s) {
			t.Fatalf("redacting logger leaked secret %q in output: %s", s, raw)
		}
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &parsed); err != nil {
		t.Fatalf("log output is not valid JSON: %v (raw=%q)", err, raw)
	}
	if parsed["trace_id"] != tc.TraceID || parsed["span_id"] != tc.SpanID {
		t.Fatalf("LogSpan missing trace correlation: got %v", parsed)
	}
	if parsed["order_id"] != "ord-77" {
		t.Fatalf("non-sensitive field corrupted: got %v", parsed["order_id"])
	}
	for _, k := range []string{"webhook_secret", "AccessToken", "DB_PASSWORD", "Authorization", "X_API_KEY"} {
		if parsed[k] != "[REDACTED]" {
			t.Fatalf("key %q = %v, want [REDACTED]", k, parsed[k])
		}
	}
}

func TestAcceptanceA_ChaosTransportFaults(t *testing.T) {
	t.Parallel()

	// Partition isolation.
	part := NewChaosTransport(ChaosConfig{Seed: 1})
	part.SetPartitioned(true)
	if out, err := part.Send(Envelope{EventID: "e1", OrderID: "o1"}); !errors.Is(err, ErrNetworkPartitioned) || len(out) != 0 {
		t.Fatalf("Send(partitioned) = (%v, %v), want ErrNetworkPartitioned", out, err)
	}
	part.SetPartitioned(false)
	if out, err := part.Send(Envelope{EventID: "e1", OrderID: "o1"}); err != nil || len(out) != 1 {
		t.Fatalf("Send(healed) = (%v, %v), want 1 envelope", out, err)
	}

	// Deterministic 100% drop.
	dropper := NewChaosTransport(ChaosConfig{DropRate: 1.0, Seed: 2})
	if _, err := dropper.Send(Envelope{EventID: "e1", OrderID: "o1"}); !errors.Is(err, ErrNetworkDropped) {
		t.Fatalf("Send(DropRate=1) err = %v, want ErrNetworkDropped", err)
	}

	// Deterministic 100% duplicate.
	duper := NewChaosTransport(ChaosConfig{DuplicateRate: 1.0, Seed: 3})
	got, err := duper.Send(Envelope{EventID: "e1", OrderID: "o1"})
	if err != nil || len(got) != 2 {
		t.Fatalf("Send(DuplicateRate=1) = (%d envelopes, %v), want 2", len(got), err)
	}

	// Reordering + Flush.
	reorder := NewChaosTransport(ChaosConfig{Reorder: true, Seed: 4})
	var received []string
	for _, id := range []string{"o1", "o2", "o3"} {
		out, err := reorder.Send(Envelope{EventID: "e-" + id, OrderID: id})
		if err != nil {
			t.Fatalf("Send(%s) error: %v", id, err)
		}
		for _, env := range out {
			received = append(received, env.OrderID)
		}
	}
	for _, env := range reorder.Flush() {
		received = append(received, env.OrderID)
	}
	if len(received) != 3 {
		t.Fatalf("reordered+flushed count = %d (%v), want 3", len(received), received)
	}
	if slices.Equal(received, []string{"o1", "o2", "o3"}) {
		t.Fatalf("Reorder=true preserved exact input order %v, expected reordering", received)
	}
}

func TestAcceptanceA_RunOrderPulsePipeline(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := NewRedactingLogger(&logBuf)
	parent := TraceContext{
		TraceID: "0af7651916cd43dd8448eb211c80319c",
		SpanID:  "b7ad6b7169203331",
		Sampled: true,
	}
	ctx := WithTrace(context.Background(), parent)

	orders := []string{"ord-05", "ord-01", "ord-04", "ord-02", "ord-03"}
	transport := NewChaosTransport(ChaosConfig{
		DropRate:      0.30,
		DuplicateRate: 0.50,
		Reorder:       true,
		Seed:          99,
	})
	rng := rand.New(rand.NewPCG(101, 202))

	delivered, attempts, err := RunOrderPulsePipeline(ctx, orders, transport, logger, rng)
	if err != nil {
		t.Fatalf("RunOrderPulsePipeline failed: %v", err)
	}
	want := []string{"ord-01", "ord-02", "ord-03", "ord-04", "ord-05"}
	if !slices.Equal(delivered, want) {
		t.Fatalf("delivered = %v, want %v", delivered, want)
	}
	if attempts < len(orders) {
		t.Fatalf("attempts = %d, want >= %d", attempts, len(orders))
	}

	// Verify structured JSON logs contain parent TraceID.
	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatalf("expected structured span logs from RunOrderPulsePipeline")
	}
	for i, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %d invalid JSON: %v", i, err)
		}
		if m["trace_id"] != parent.TraceID {
			t.Fatalf("log line %d trace_id = %v, want %q", i, m["trace_id"], parent.TraceID)
		}
	}

	// Context cancellation during persistent partition aborts promptly.
	partTransport := NewChaosTransport(ChaosConfig{Seed: 7})
	partTransport.SetPartitioned(true)
	cancelCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, _, err = RunOrderPulsePipeline(cancelCtx, []string{"ord-blocked"}, partTransport, logger, rng)
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("partitioned canceled pipeline err = %v, want context cancellation", err)
	}
}
