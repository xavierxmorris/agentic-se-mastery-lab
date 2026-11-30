package a10capstone

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotImplemented     = errors.New("a10: not implemented")
	ErrInvalidTraceparent = errors.New("a10: invalid W3C traceparent")
	ErrNetworkDropped     = errors.New("a10: network dropped packet")
	ErrNetworkPartitioned = errors.New("a10: network partitioned")
)

const hexDigits = "0123456789abcdef"

// TraceContext holds parsed W3C Trace Context identifiers.
type TraceContext struct {
	TraceID string
	SpanID  string
	Sampled bool
}

func isLowerHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isAllZero(s string) bool {
	for i := range len(s) {
		if s[i] != '0' {
			return false
		}
	}
	return true
}

func hexNibble(c byte) byte {
	if c >= '0' && c <= '9' {
		return c - '0'
	}
	return c - 'a' + 10
}

func formatUint64Hex(v uint64) string {
	var buf [16]byte
	for i := 15; i >= 0; i-- {
		buf[i] = hexDigits[v&0x0f]
		v >>= 4
	}
	return string(buf[:])
}

func formatTraceIDHex(hi, lo uint64) string {
	var buf [32]byte
	for i := 15; i >= 0; i-- {
		buf[i] = hexDigits[hi&0x0f]
		hi >>= 4
	}
	for i := 31; i >= 16; i-- {
		buf[i] = hexDigits[lo&0x0f]
		lo >>= 4
	}
	return string(buf[:])
}

func nextNonZeroUint64(rng *rand.Rand) uint64 {
	for {
		var v uint64
		if rng != nil {
			v = rng.Uint64()
		} else {
			v = rand.Uint64()
		}
		if v != 0 {
			return v
		}
	}
}

func newRootTrace(rng *rand.Rand) TraceContext {
	var hi, lo uint64
	for hi == 0 && lo == 0 {
		if rng != nil {
			hi = rng.Uint64()
			lo = rng.Uint64()
		} else {
			hi = rand.Uint64()
			lo = rand.Uint64()
		}
	}
	return TraceContext{
		TraceID: formatTraceIDHex(hi, lo),
		SpanID:  formatUint64Hex(nextNonZeroUint64(rng)),
		Sampled: true,
	}
}

// ParseTraceparent parses a strict W3C traceparent header:
// "00-<32 lowercase hex>-<16 lowercase hex>-<2 lowercase hex>".
func ParseTraceparent(header string) (TraceContext, error) {
	if len(header) != 55 || header[2] != '-' || header[35] != '-' || header[52] != '-' {
		return TraceContext{}, ErrInvalidTraceparent
	}
	version := header[0:2]
	traceID := header[3:35]
	spanID := header[36:52]
	flags := header[53:55]

	if version != "00" {
		return TraceContext{}, ErrInvalidTraceparent
	}
	if !isLowerHex(traceID) || isAllZero(traceID) {
		return TraceContext{}, ErrInvalidTraceparent
	}
	if !isLowerHex(spanID) || isAllZero(spanID) {
		return TraceContext{}, ErrInvalidTraceparent
	}
	if !isLowerHex(flags) {
		return TraceContext{}, ErrInvalidTraceparent
	}

	flagsByte := (hexNibble(flags[0]) << 4) | hexNibble(flags[1])
	return TraceContext{
		TraceID: traceID,
		SpanID:  spanID,
		Sampled: (flagsByte & 0x01) == 0x01,
	}, nil
}

// String formats TraceContext as a canonical W3C traceparent header.
func (tc TraceContext) String() string {
	var buf [55]byte
	buf[0] = '0'
	buf[1] = '0'
	buf[2] = '-'
	copy(buf[3:35], tc.TraceID)
	buf[35] = '-'
	copy(buf[36:52], tc.SpanID)
	buf[52] = '-'
	buf[53] = '0'
	if tc.Sampled {
		buf[54] = '1'
	} else {
		buf[54] = '0'
	}
	return string(buf[:])
}

// NewChildSpan derives a child span preserving exact TraceID and Sampled
// while generating a fresh non-zero 16-lowercase-hex SpanID.
func (tc TraceContext) NewChildSpan(rng *rand.Rand) TraceContext {
	spanID := formatUint64Hex(nextNonZeroUint64(rng))
	for spanID == tc.SpanID {
		spanID = formatUint64Hex(nextNonZeroUint64(rng))
	}
	return TraceContext{
		TraceID: tc.TraceID,
		SpanID:  spanID,
		Sampled: tc.Sampled,
	}
}

type traceCtxKey struct{}

// WithTrace stores tc on ctx for downstream correlation.
func WithTrace(ctx context.Context, tc TraceContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, traceCtxKey{}, tc)
}

// TraceFromContext extracts a TraceContext previously attached via WithTrace.
func TraceFromContext(ctx context.Context) (TraceContext, bool) {
	if ctx == nil {
		return TraceContext{}, false
	}
	tc, ok := ctx.Value(traceCtxKey{}).(TraceContext)
	if !ok || tc.TraceID == "" || tc.SpanID == "" {
		return TraceContext{}, false
	}
	return tc, true
}

var sensitiveAttrFragments = []string{
	"secret",
	"token",
	"password",
	"authorization",
	"api_key",
}

func isSensitiveAttrKey(key string) bool {
	lower := strings.ToLower(key)
	for _, frag := range sensitiveAttrFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

// NewRedactingLogger returns a JSON slog.Logger whose ReplaceAttr redacts values
// to "[REDACTED]" whenever the attribute key (case-insensitively) contains
// "secret", "token", "password", "authorization", or "api_key".
func NewRedactingLogger(w io.Writer) *slog.Logger {
	if w == nil {
		w = io.Discard
	}
	handler := slog.NewJSONHandler(w, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if isSensitiveAttrKey(a.Key) {
				return slog.String(a.Key, "[REDACTED]")
			}
			for _, g := range groups {
				if isSensitiveAttrKey(g) {
					return slog.String(a.Key, "[REDACTED]")
				}
			}
			return a
		},
	})
	return slog.New(handler)
}

// LogSpan emits a structured info log via logger, automatically attaching
// "trace_id" and "span_id" from ctx when present alongside attrs.
func LogSpan(ctx context.Context, logger *slog.Logger, msg string, attrs ...any) {
	if logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if tc, ok := TraceFromContext(ctx); ok {
		args := make([]any, 0, len(attrs)+4)
		args = append(args, "trace_id", tc.TraceID, "span_id", tc.SpanID)
		args = append(args, attrs...)
		logger.InfoContext(ctx, msg, args...)
		return
	}
	logger.InfoContext(ctx, msg, attrs...)
}

// Envelope is a message unit carried across ChaosTransport.
type Envelope struct {
	EventID     string
	OrderID     string
	Traceparent string
	Payload     string
}

// ChaosConfig controls deterministic fault injection in ChaosTransport.
type ChaosConfig struct {
	DropRate      float64
	DuplicateRate float64
	Reorder       bool
	Seed          uint64
}

// ChaosTransport simulates deterministic packet drops, duplicates, reordering,
// and network partitions in-process.
type ChaosTransport struct {
	mu          sync.Mutex
	cfg         ChaosConfig
	rng         *rand.Rand
	partitioned bool
	pending     []Envelope
}

// NewChaosTransport constructs a deterministic fault-injecting ChaosTransport.
func NewChaosTransport(cfg ChaosConfig) *ChaosTransport {
	return &ChaosTransport{
		cfg: cfg,
		rng: rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15)),
	}
}

// SetPartitioned toggles whether the network is currently partitioned.
func (t *ChaosTransport) SetPartitioned(p bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.partitioned = p
}

// Send injects partitions, drops, duplicates, and optional reordering.
func (t *ChaosTransport) Send(env Envelope) ([]Envelope, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.partitioned {
		return nil, ErrNetworkPartitioned
	}
	if t.cfg.DropRate > 0 && t.rng.Float64() < t.cfg.DropRate {
		return nil, ErrNetworkDropped
	}

	emitted := []Envelope{env}
	if t.cfg.DuplicateRate > 0 && t.rng.Float64() < t.cfg.DuplicateRate {
		emitted = append(emitted, env)
	}

	if !t.cfg.Reorder {
		return emitted, nil
	}

	t.pending = append(t.pending, emitted...)
	if len(t.pending) < 2 {
		return nil, nil
	}

	out := make([]Envelope, len(t.pending))
	for i := range t.pending {
		out[len(t.pending)-1-i] = t.pending[i]
	}
	t.pending = t.pending[:0]
	return out, nil
}

// Flush drains any envelopes currently buffered for reordering.
func (t *ChaosTransport) Flush() []Envelope {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.pending) == 0 {
		return nil
	}
	out := make([]Envelope, len(t.pending))
	for i := range t.pending {
		out[len(t.pending)-1-i] = t.pending[i]
	}
	t.pending = t.pending[:0]
	return out
}

// RunOrderPulsePipeline processes orders with correlated W3C spans over transport
// using bounded retries, deduplicating delivered envelopes by EventID, logging spans
// via LogSpan, and returning sorted unique delivered order IDs and total send attempts.
func RunOrderPulsePipeline(
	ctx context.Context,
	orders []string,
	transport *ChaosTransport,
	logger *slog.Logger,
	rng *rand.Rand,
) (delivered []string, attempts int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if transport == nil {
		return nil, 0, ErrNetworkPartitioned
	}

	parentTrace, ok := TraceFromContext(ctx)
	if !ok {
		parentTrace = newRootTrace(rng)
	}

	seenEvents := make(map[string]struct{}, len(orders))
	delivered = make([]string, 0, len(orders))

	consume := func(batch []Envelope) {
		for _, recv := range batch {
			if _, dup := seenEvents[recv.EventID]; dup {
				continue
			}
			seenEvents[recv.EventID] = struct{}{}
			delivered = append(delivered, recv.OrderID)

			recvCtx := ctx
			if parsed, parseErr := ParseTraceparent(recv.Traceparent); parseErr == nil {
				recvCtx = WithTrace(ctx, parsed)
			} else {
				recvCtx = WithTrace(ctx, parentTrace)
			}
			LogSpan(recvCtx, logger, "order_delivered", "event_id", recv.EventID, "order_id", recv.OrderID)
		}
	}

	const maxAttemptsPerOrder = 100

	for _, orderID := range orders {
		childSpan := parentTrace.NewChildSpan(rng)
		spanCtx := WithTrace(ctx, childSpan)
		env := Envelope{
			EventID:     "evt-" + orderID,
			OrderID:     orderID,
			Traceparent: childSpan.String(),
			Payload:     "order:" + orderID,
		}

		var sent bool
		var lastErr error
		for attempt := range maxAttemptsPerOrder {
			if err := ctx.Err(); err != nil {
				return nil, attempts, err
			}
			attempts++
			batch, sendErr := transport.Send(env)
			if sendErr == nil {
				consume(batch)
				sent = true
				break
			}
			lastErr = sendErr
			LogSpan(spanCtx, logger, "order_send_retry", "order_id", orderID, "attempt", attempt+1, "error", sendErr.Error())

			if errors.Is(sendErr, ErrNetworkPartitioned) {
				timer := time.NewTimer(time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, attempts, ctx.Err()
				case <-timer.C:
				}
			}
		}
		if !sent {
			return nil, attempts, lastErr
		}
	}

	consume(transport.Flush())
	slices.Sort(delivered)
	return delivered, attempts, nil
}
