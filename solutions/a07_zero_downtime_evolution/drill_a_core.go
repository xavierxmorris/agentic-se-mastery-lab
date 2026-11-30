package a07evolution

import (
	"errors"
	"fmt"
	"math"
	"sync"
)

// Sentinel errors defining the module contract.
var (
	ErrNotImplemented     = errors.New("a07evolution: not implemented")
	ErrUnsupportedVersion = errors.New("a07evolution: unsupported schema version")
	ErrUpcastCycle        = errors.New("a07evolution: upcaster cycle detected")
	ErrInvalidDecimal     = errors.New("a07evolution: invalid decimal amount")
	ErrMissingField       = errors.New("a07evolution: missing required field")
)

// EventEnvelope carries a versioned domain event whose Payload preserves
// arbitrary unknown forward-compatible extension keys.
type EventEnvelope struct {
	EventType     string         `json:"event_type"`
	SchemaVersion int            `json:"schema_version"`
	Payload       map[string]any `json:"payload"`
}

// UpcasterFunc transforms an event from one schema version to a strictly higher
// schema version without mutating the caller's input payload.
type UpcasterFunc func(EventEnvelope) (EventEnvelope, error)

type upcastEdge struct {
	toVersion int
	fn        UpcasterFunc
}

// UpcasterRegistry stores deterministic forward-only upcaster hops per event type.
type UpcasterRegistry struct {
	mu    sync.RWMutex
	edges map[string]map[int]upcastEdge
}

// NewUpcasterRegistry creates an empty UpcasterRegistry.
func NewUpcasterRegistry() *UpcasterRegistry {
	return &UpcasterRegistry{
		edges: make(map[string]map[int]upcastEdge),
	}
}

// Register registers a forward-only upcaster hop from fromVersion to toVersion
// for eventType.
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

// UpcastTo upgrades env deterministically to targetVersion by chaining
// registered hops without mutating env.Payload.
func (r *UpcasterRegistry) UpcastTo(env EventEnvelope, targetVersion int) (EventEnvelope, error) {
	if env.SchemaVersion < 1 || targetVersion < 1 {
		return EventEnvelope{}, fmt.Errorf("%w: invalid version (from v%d to v%d)", ErrUnsupportedVersion, env.SchemaVersion, targetVersion)
	}
	if env.SchemaVersion > targetVersion {
		return EventEnvelope{}, fmt.Errorf("%w: cannot downgrade %s from v%d to v%d", ErrUnsupportedVersion, env.EventType, env.SchemaVersion, targetVersion)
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
			return EventEnvelope{}, fmt.Errorf("%w: hop v%d->v%d overshoots target v%d", ErrUnsupportedVersion, cur.SchemaVersion, edge.toVersion, targetVersion)
		}

		next, err := edge.fn(cloneEnvelope(cur))
		if err != nil {
			return EventEnvelope{}, err
		}
		if next.SchemaVersion <= cur.SchemaVersion || visited[next.SchemaVersion] {
			return EventEnvelope{}, fmt.Errorf("%w: upcaster for %s did not strictly advance from v%d (got v%d)", ErrUpcastCycle, cur.EventType, cur.SchemaVersion, next.SchemaVersion)
		}
		if next.SchemaVersion != edge.toVersion {
			return EventEnvelope{}, fmt.Errorf("%w: upcaster for %s returned v%d, expected v%d", ErrUnsupportedVersion, cur.EventType, next.SchemaVersion, edge.toVersion)
		}
		visited[next.SchemaVersion] = true
		cur = next
	}

	if cur.SchemaVersion != targetVersion {
		return EventEnvelope{}, fmt.Errorf("%w: ended at v%d, expected v%d", ErrUnsupportedVersion, cur.SchemaVersion, targetVersion)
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

// ParseDecimalToCents parses a non-negative decimal currency string into exact
// integer cents with ZERO floating-point arithmetic.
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
			return 0, fmt.Errorf("%w: fractional part must have 1 or 2 digits in %q", ErrInvalidDecimal, s)
		}
	}
	if len(wholePart) == 0 {
		return 0, fmt.Errorf("%w: missing whole digits in %q", ErrInvalidDecimal, s)
	}

	var dollars int64
	for i := 0; i < len(wholePart); i++ {
		ch := wholePart[i]
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("%w: non-digit character in %q", ErrInvalidDecimal, s)
		}
		d := int64(ch - '0')
		if dollars > (math.MaxInt64-d)/10 {
			return 0, fmt.Errorf("%w: integer overflow in %q", ErrInvalidDecimal, s)
		}
		dollars = dollars*10 + d
	}

	var cents int64
	switch len(fracPart) {
	case 1:
		ch := fracPart[0]
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("%w: non-digit fractional character in %q", ErrInvalidDecimal, s)
		}
		cents = int64(ch-'0') * 10
	case 2:
		c0, c1 := fracPart[0], fracPart[1]
		if c0 < '0' || c0 > '9' || c1 < '0' || c1 > '9' {
			return 0, fmt.Errorf("%w: non-digit fractional character in %q", ErrInvalidDecimal, s)
		}
		cents = int64(c0-'0')*10 + int64(c1-'0')
	}

	if dollars > (math.MaxInt64-cents)/100 {
		return 0, fmt.Errorf("%w: cents overflow in %q", ErrInvalidDecimal, s)
	}
	return dollars*100 + cents, nil
}

// DefaultOrderRegistry returns an UpcasterRegistry pre-wired with OrderPulse
// "order.created" v1->v2 and v2->v3 upcasters.
func DefaultOrderRegistry() *UpcasterRegistry {
	reg := NewUpcasterRegistry()
	_ = reg.Register("order.created", 1, 2, upcastOrderV1ToV2)
	_ = reg.Register("order.created", 2, 3, upcastOrderV2ToV3)
	return reg
}

func upcastOrderV1ToV2(env EventEnvelope) (EventEnvelope, error) {
	out := cloneEnvelope(env)
	if out.Payload == nil {
		return EventEnvelope{}, fmt.Errorf("%w: payload is nil", ErrMissingField)
	}

	rawAmt, ok := out.Payload["amount_dollars"]
	if !ok {
		return EventEnvelope{}, fmt.Errorf("%w: amount_dollars", ErrMissingField)
	}
	amtStr, ok := rawAmt.(string)
	if !ok {
		return EventEnvelope{}, fmt.Errorf("%w: amount_dollars must be a string", ErrInvalidDecimal)
	}
	cents, err := ParseDecimalToCents(amtStr)
	if err != nil {
		return EventEnvelope{}, err
	}

	out.Payload["amount_cents"] = cents
	delete(out.Payload, "amount_dollars")

	if isMissingOrEmpty(out.Payload, "currency") {
		out.Payload["currency"] = "USD"
	}
	if isMissingOrEmpty(out.Payload, "tenant_id") {
		out.Payload["tenant_id"] = "default"
	}
	out.SchemaVersion = 2
	return out, nil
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
		return EventEnvelope{}, fmt.Errorf("%w: currency must be a non-empty string", ErrMissingField)
	}

	out.Payload["money"] = map[string]any{
		"cents":    cents,
		"currency": currency,
	}
	delete(out.Payload, "amount_cents")
	delete(out.Payload, "currency")

	if isMissingOrEmpty(out.Payload, "shipping_tier") {
		out.Payload["shipping_tier"] = "standard"
	}
	out.SchemaVersion = 3
	return out, nil
}

// ExpandContractAdapter implements expand-contract dual-read and dual-write
// transitions between legacy "customer" and new "customer_id" fields.
type ExpandContractAdapter struct{}

// DualReadCustomerID reads "customer_id" first, falling back to legacy
// "customer" if "customer_id" is absent or empty.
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

// DualWriteCustomerID returns a deep-cloned map containing both "customer_id"
// and legacy "customer" set to id without mutating rec.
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
			return 0, fmt.Errorf("%w: negative cents %d", ErrInvalidDecimal, x)
		}
		return x, nil
	case int:
		if x < 0 {
			return 0, fmt.Errorf("%w: negative cents %d", ErrInvalidDecimal, x)
		}
		return int64(x), nil
	case int32:
		if x < 0 {
			return 0, fmt.Errorf("%w: negative cents %d", ErrInvalidDecimal, x)
		}
		return int64(x), nil
	case uint:
		if uint64(x) > math.MaxInt64 {
			return 0, fmt.Errorf("%w: cents overflow", ErrInvalidDecimal)
		}
		return int64(x), nil
	case uint64:
		if x > math.MaxInt64 {
			return 0, fmt.Errorf("%w: cents overflow", ErrInvalidDecimal)
		}
		return int64(x), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x || x < 0 || x >= float64(math.MaxInt64) {
			return 0, fmt.Errorf("%w: invalid numeric amount_cents %v", ErrInvalidDecimal, x)
		}
		return int64(x), nil
	default:
		return 0, fmt.Errorf("%w: unsupported amount_cents type %T", ErrInvalidDecimal, v)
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
