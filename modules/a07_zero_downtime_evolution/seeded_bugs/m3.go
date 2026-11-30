//go:build ignore

package a07evolution

import (
	"errors"
	"fmt"
	"math"
	"sync"
)

// Seeded Mutant m3: v1 -> v2 upcaster rebuilds a fresh payload containing only
// known fields, silently dropping all unknown forward-compatible extension keys.

var (
	ErrNotImplemented     = errors.New("a07evolution: not implemented")
	ErrUnsupportedVersion = errors.New("a07evolution: unsupported schema version")
	ErrUpcastCycle        = errors.New("a07evolution: upcaster cycle detected")
	ErrInvalidDecimal     = errors.New("a07evolution: invalid decimal amount")
	ErrMissingField       = errors.New("a07evolution: missing required field")
)

type EventEnvelope struct {
	EventType     string         `json:"event_type"`
	SchemaVersion int            `json:"schema_version"`
	Payload       map[string]any `json:"payload"`
}

type UpcasterFunc func(EventEnvelope) (EventEnvelope, error)

type upcastEdge struct {
	toVersion int
	fn        UpcasterFunc
}

type UpcasterRegistry struct {
	mu    sync.RWMutex
	edges map[string]map[int]upcastEdge
}

func NewUpcasterRegistry() *UpcasterRegistry {
	return &UpcasterRegistry{
		edges: make(map[string]map[int]upcastEdge),
	}
}

func (r *UpcasterRegistry) Register(eventType string, fromVersion, toVersion int, fn UpcasterFunc) error {
	if eventType == "" || fn == nil {
		return fmt.Errorf("%w: eventType and upcaster func are required", ErrMissingField)
	}
	if fromVersion < 1 {
		return fmt.Errorf("%w: fromVersion must be >= 1, got %d", ErrUnsupportedVersion, fromVersion)
	}
	if toVersion <= fromVersion {
		return fmt.Errorf("%w: toVersion (%d) must be > fromVersion (%d)", ErrUpcastCycle, toVersion, fromVersion)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.edges == nil {
		r.edges = make(map[string]map[int]upcastEdge)
	}
	byVer := r.edges[eventType]
	if byVer == nil {
		byVer = make(map[int]upcastEdge)
		r.edges[eventType] = byVer
	}
	if _, exists := byVer[fromVersion]; exists {
		return fmt.Errorf("%w: duplicate edge for %s from v%d", ErrUpcastCycle, eventType, fromVersion)
	}
	byVer[fromVersion] = upcastEdge{toVersion: toVersion, fn: fn}
	return nil
}

func (r *UpcasterRegistry) UpcastTo(env EventEnvelope, targetVersion int) (EventEnvelope, error) {
	if env.SchemaVersion < 1 || targetVersion < 1 {
		return EventEnvelope{}, fmt.Errorf("%w: invalid version", ErrUnsupportedVersion)
	}
	if env.SchemaVersion > targetVersion {
		return EventEnvelope{}, fmt.Errorf("%w: cannot downgrade", ErrUnsupportedVersion)
	}
	cur := cloneEnvelope(env)
	if cur.SchemaVersion == targetVersion {
		return cur, nil
	}
	visited := map[int]bool{cur.SchemaVersion: true}
	for cur.SchemaVersion < targetVersion {
		edge, ok := r.lookupEdge(cur.EventType, cur.SchemaVersion)
		if !ok {
			return EventEnvelope{}, fmt.Errorf("%w: no upcaster for %s from v%d", ErrUnsupportedVersion, cur.EventType, cur.SchemaVersion)
		}
		if edge.toVersion > targetVersion {
			return EventEnvelope{}, fmt.Errorf("%w: hop overshoots target", ErrUnsupportedVersion)
		}
		next, err := edge.fn(cloneEnvelope(cur))
		if err != nil {
			return EventEnvelope{}, err
		}
		if next.SchemaVersion <= cur.SchemaVersion || visited[next.SchemaVersion] {
			return EventEnvelope{}, fmt.Errorf("%w: cycle", ErrUpcastCycle)
		}
		if next.SchemaVersion != edge.toVersion {
			return EventEnvelope{}, fmt.Errorf("%w: unexpected target version", ErrUnsupportedVersion)
		}
		visited[next.SchemaVersion] = true
		cur = next
	}
	return cur, nil
}

func (r *UpcasterRegistry) lookupEdge(eventType string, fromVersion int) (upcastEdge, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	byVer := r.edges[eventType]
	if byVer == nil {
		return upcastEdge{}, false
	}
	edge, ok := byVer[fromVersion]
	return edge, ok
}

func ParseDecimalToCents(s string) (int64, error) {
	if len(s) == 0 {
		return 0, fmt.Errorf("%w: empty string", ErrInvalidDecimal)
	}
	dotIdx := -1
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			if dotIdx != -1 {
				return 0, fmt.Errorf("%w: multiple decimal points in %q", ErrInvalidDecimal, s)
			}
			dotIdx = i
		}
	}
	wholePart := s
	fracPart := ""
	if dotIdx != -1 {
		wholePart = s[:dotIdx]
		fracPart = s[dotIdx+1:]
		if len(fracPart) == 0 || len(fracPart) > 2 {
			return 0, fmt.Errorf("%w: invalid fraction in %q", ErrInvalidDecimal, s)
		}
	}
	if len(wholePart) == 0 {
		return 0, fmt.Errorf("%w: missing whole digits in %q", ErrInvalidDecimal, s)
	}
	var dollars int64
	for i := 0; i < len(wholePart); i++ {
		ch := wholePart[i]
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("%w: non-digit in %q", ErrInvalidDecimal, s)
		}
		d := int64(ch - '0')
		if dollars > (math.MaxInt64-d)/10 {
			return 0, fmt.Errorf("%w: overflow in %q", ErrInvalidDecimal, s)
		}
		dollars = dollars*10 + d
	}
	var cents int64
	switch len(fracPart) {
	case 1:
		ch := fracPart[0]
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("%w: non-digit in %q", ErrInvalidDecimal, s)
		}
		cents = int64(ch-'0') * 10
	case 2:
		c0, c1 := fracPart[0], fracPart[1]
		if c0 < '0' || c0 > '9' || c1 < '0' || c1 > '9' {
			return 0, fmt.Errorf("%w: non-digit in %q", ErrInvalidDecimal, s)
		}
		cents = int64(c0-'0')*10 + int64(c1-'0')
	}
	if dollars > (math.MaxInt64-cents)/100 {
		return 0, fmt.Errorf("%w: overflow in %q", ErrInvalidDecimal, s)
	}
	return dollars*100 + cents, nil
}

func DefaultOrderRegistry() *UpcasterRegistry {
	reg := NewUpcasterRegistry()
	_ = reg.Register("order.created", 1, 2, upcastOrderV1ToV2)
	_ = reg.Register("order.created", 2, 3, upcastOrderV2ToV3)
	return reg
}

// MUTANT BUG (m3): constructs a fresh map with ONLY known fields, silently
// dropping unknown extension keys!
func upcastOrderV1ToV2(env EventEnvelope) (EventEnvelope, error) {
	if env.Payload == nil {
		return EventEnvelope{}, fmt.Errorf("%w: payload is nil", ErrMissingField)
	}
	rawAmt, ok := env.Payload["amount_dollars"]
	if !ok {
		return EventEnvelope{}, fmt.Errorf("%w: amount_dollars", ErrMissingField)
	}
	amtStr, ok := rawAmt.(string)
	if !ok {
		return EventEnvelope{}, fmt.Errorf("%w: amount_dollars must be string", ErrInvalidDecimal)
	}
	cents, err := ParseDecimalToCents(amtStr)
	if err != nil {
		return EventEnvelope{}, err
	}

	currency := "USD"
	if c, ok := env.Payload["currency"].(string); ok && c != "" {
		currency = c
	}
	tenantID := "default"
	if tid, ok := env.Payload["tenant_id"].(string); ok && tid != "" {
		tenantID = tid
	}

	rebuilt := map[string]any{
		"amount_cents": cents,
		"currency":     currency,
		"tenant_id":    tenantID,
	}
	if oid, ok := env.Payload["order_id"]; ok {
		rebuilt["order_id"] = oid
	}
	if st, ok := env.Payload["shipping_tier"]; ok {
		rebuilt["shipping_tier"] = st
	}

	return EventEnvelope{
		EventType:     env.EventType,
		SchemaVersion: 2,
		Payload:       rebuilt,
	}, nil
}

func upcastOrderV2ToV3(env EventEnvelope) (EventEnvelope, error) {
	out := cloneEnvelope(env)
	if out.Payload == nil {
		return EventEnvelope{}, fmt.Errorf("%w: payload is nil", ErrMissingField)
	}
	rawCents, ok := out.Payload["amount_cents"]
	if !ok {
		return EventEnvelope{}, fmt.Errorf("%w: amount_cents", ErrMissingField)
	}
	cents, err := extractNonNegativeInt64(rawCents)
	if err != nil {
		return EventEnvelope{}, err
	}
	rawCurrency, ok := out.Payload["currency"]
	if !ok {
		return EventEnvelope{}, fmt.Errorf("%w: currency", ErrMissingField)
	}
	currency, ok := rawCurrency.(string)
	if !ok || currency == "" {
		return EventEnvelope{}, fmt.Errorf("%w: currency", ErrMissingField)
	}
	out.Payload["money"] = map[string]any{"cents": cents, "currency": currency}
	delete(out.Payload, "amount_cents")
	delete(out.Payload, "currency")
	if isMissingOrEmpty(out.Payload, "shipping_tier") {
		out.Payload["shipping_tier"] = "standard"
	}
	out.SchemaVersion = 3
	return out, nil
}

type ExpandContractAdapter struct{}

func (ExpandContractAdapter) DualReadCustomerID(rec map[string]any) (string, error) {
	if rec == nil {
		return "", fmt.Errorf("%w: record is nil", ErrMissingField)
	}
	if v, ok := rec["customer_id"].(string); ok && v != "" {
		return v, nil
	}
	if v, ok := rec["customer"].(string); ok && v != "" {
		return v, nil
	}
	return "", fmt.Errorf("%w: neither customer_id nor customer found", ErrMissingField)
}

func (ExpandContractAdapter) DualWriteCustomerID(rec map[string]any, id string) map[string]any {
	out := cloneMap(rec)
	if out == nil {
		out = make(map[string]any, 2)
	}
	out["customer_id"] = id
	out["customer"] = id
	return out
}

func isMissingOrEmpty(m map[string]any, key string) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return true
	}
	if s, ok := v.(string); ok && s == "" {
		return true
	}
	return false
}

func extractNonNegativeInt64(v any) (int64, error) {
	switch x := v.(type) {
	case int64:
		if x < 0 {
			return 0, ErrInvalidDecimal
		}
		return x, nil
	case int:
		if x < 0 {
			return 0, ErrInvalidDecimal
		}
		return int64(x), nil
	case int32:
		if x < 0 {
			return 0, ErrInvalidDecimal
		}
		return int64(x), nil
	case uint:
		if uint64(x) > math.MaxInt64 {
			return 0, ErrInvalidDecimal
		}
		return int64(x), nil
	case uint64:
		if x > math.MaxInt64 {
			return 0, ErrInvalidDecimal
		}
		return int64(x), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x || x < 0 || x >= float64(math.MaxInt64) {
			return 0, ErrInvalidDecimal
		}
		return int64(x), nil
	default:
		return 0, ErrInvalidDecimal
	}
}

func cloneEnvelope(env EventEnvelope) EventEnvelope {
	return EventEnvelope{
		EventType:     env.EventType,
		SchemaVersion: env.SchemaVersion,
		Payload:       cloneMap(env.Payload),
	}
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneValue(v)
	}
	return dst
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMap(x)
	case []any:
		cp := make([]any, len(x))
		for i := range x {
			cp[i] = cloneValue(x[i])
		}
		return cp
	case []map[string]any:
		cp := make([]map[string]any, len(x))
		for i := range x {
			cp[i] = cloneMap(x[i])
		}
		return cp
	default:
		return v
	}
}
