package a10capstone

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
)

// IncidentRecord represents an incoming distributed incident event to trace and serialize.
type IncidentRecord struct {
	OrderID     string
	TenantID    string
	Traceparent string
	AuthHeader  string
	Payload     string
}

type serializedIncident struct {
	OrderID     string `json:"order_id"`
	TenantID    string `json:"tenant_id"`
	TraceID     string `json:"trace_id"`
	SpanID      string `json:"span_id"`
	Traceparent string `json:"traceparent"`
	Payload     string `json:"payload"`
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
// logs each processed record via LogSpan without ever emitting raw AuthHeader,
// respects ctx cancellation, and serializes JSONL using a pre-sized strings.Builder.
func (p *IncidentProcessor) ProcessAndSerialize(
	ctx context.Context,
	records []IncidentRecord,
) (string, []TraceContext, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}

	emitted := make([]TraceContext, 0, len(records))
	var sb strings.Builder
	sb.Grow(len(records) * 200)

	var row serializedIncident
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}

		parent, err := ParseTraceparent(rec.Traceparent)
		if err != nil {
			return "", nil, fmt.Errorf("incident %s: %w", rec.OrderID, err)
		}

		child := parent.NewChildSpan(p.rng)
		emitted = append(emitted, child)

		if p.logger != nil {
			spanCtx := WithTrace(ctx, child)
			LogSpan(
				spanCtx,
				p.logger,
				"incident_processed",
				"order_id", rec.OrderID,
				"tenant_id", rec.TenantID,
				"authorization", "[REDACTED]",
			)
		}

		row = serializedIncident{
			OrderID:     rec.OrderID,
			TenantID:    rec.TenantID,
			TraceID:     child.TraceID,
			SpanID:      child.SpanID,
			Traceparent: child.String(),
			Payload:     rec.Payload,
		}
		if err := json.MarshalWrite(&sb, &row); err != nil {
			return "", nil, fmt.Errorf("marshal incident %s: %w", rec.OrderID, err)
		}
		sb.WriteByte('\n')
	}

	return sb.String(), emitted, nil
}
