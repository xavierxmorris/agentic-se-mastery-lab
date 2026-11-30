package a10capstone

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
)

// IncidentRecord represents an incoming distributed incident event to trace and serialize.
type IncidentRecord struct {
	OrderID     string
	TenantID    string
	Traceparent string
	AuthHeader  string
	Payload     string
}

// IncidentProcessor correlates W3C spans across incident records, emits redacted
// structured logs, and serializes JSONL telemetry within a linear allocation budget.
type IncidentProcessor struct {
	logger *slog.Logger
	rng    *rand.Rand
}

// NewIncidentProcessor constructs an IncidentProcessor.
func NewIncidentProcessor(logger *slog.Logger, rng *rand.Rand) *IncidentProcessor {
	return &IncidentProcessor{
		logger: logger,
		rng:    rng,
	}
}

// ProcessAndSerialize propagates each record's W3C TraceID into a child span,
// logs each processed record via LogSpan without leaking AuthHeader, and returns
// JSONL serialized records along with the emitted child TraceContexts.
//
// WARNING (Drill B — AI-Generated Code Audit):
// This plausible starter hides 4 realistic production incident defects:
//  1. Generates a brand-new random TraceID per record (orphaning distributed traces!)
//  2. Logs "raw_auth_header" and embeds raw AuthHeader in serialized JSONL (credential leak!)
//  3. Accumulates output with O(N^2) string concatenation (out = out + line + "\n")
//  4. Ignores ctx.Err() cancellation inside the processing loop!
func (p *IncidentProcessor) ProcessAndSerialize(
	ctx context.Context,
	records []IncidentRecord,
) (string, []TraceContext, error) {
	var result string
	var emitted []TraceContext

	for _, rec := range records {
		// Flaw 4: completely ignores ctx.Err() cancellation!

		// Flaw 1: ignores rec.Traceparent and mints an orphaned random TraceID every time!
		var hi, lo, span uint64
		if p.rng != nil {
			hi = p.rng.Uint64()
			lo = p.rng.Uint64()
			span = p.rng.Uint64()
		} else {
			hi = rand.Uint64()
			lo = rand.Uint64()
			span = rand.Uint64()
		}
		if hi == 0 && lo == 0 {
			lo = 1
		}
		if span == 0 {
			span = 1
		}
		child := TraceContext{
			TraceID: fmt.Sprintf("%016x%016x", hi, lo),
			SpanID:  fmt.Sprintf("%016x", span),
			Sampled: true,
		}
		emitted = append(emitted, child)

		// Flaw 2: logs raw credential under a non-matching key AND puts it in JSONL output!
		spanCtx := WithTrace(ctx, child)
		LogSpan(
			spanCtx,
			p.logger,
			"incident_processed",
			"order_id", rec.OrderID,
			"tenant_id", rec.TenantID,
			"raw_auth_header", rec.AuthHeader,
		)

		row := map[string]string{
			"order_id":    rec.OrderID,
			"tenant_id":   rec.TenantID,
			"trace_id":    child.TraceID,
			"span_id":     child.SpanID,
			"traceparent": child.String(),
			"payload":     rec.Payload,
			"auth":        rec.AuthHeader,
		}
		b, err := json.Marshal(row)
		if err != nil {
			return "", nil, err
		}

		// Flaw 3: O(N^2) string concatenation copies the entire accumulated string on every record!
		result = result + string(b) + "\n"
	}

	return result, emitted, nil
}
