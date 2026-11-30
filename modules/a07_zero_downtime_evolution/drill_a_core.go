package a07evolution

import "errors"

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

// UpcasterRegistry stores deterministic forward-only upcaster hops per event type.
type UpcasterRegistry struct {
	// TODO(Drill A): store registered hops safely (e.g. map[eventType]map[fromVersion]hop).
}

// NewUpcasterRegistry creates an empty UpcasterRegistry.
func NewUpcasterRegistry() *UpcasterRegistry {
	return &UpcasterRegistry{}
}

// Register registers a forward-only upcaster hop from fromVersion to toVersion
// for eventType. It must reject empty eventType, nil fn, non-positive versions,
// non-increasing hops (toVersion <= fromVersion), and duplicate edges for the
// same (eventType, fromVersion).
func (r *UpcasterRegistry) Register(eventType string, fromVersion, toVersion int, fn UpcasterFunc) error {
	return ErrNotImplemented
}

// UpcastTo upgrades env deterministically to targetVersion by chaining
// registered hops without mutating env.Payload.
//
// Contract:
//   - If env.SchemaVersion == targetVersion, return a deep-cloned copy unchanged.
//   - If env.SchemaVersion > targetVersion, return ErrUnsupportedVersion (never downgrade).
//   - If a hop is missing or overshoots targetVersion, return ErrUnsupportedVersion.
//   - Guard against cycles or non-advancing upcasters with ErrUpcastCycle.
func (r *UpcasterRegistry) UpcastTo(env EventEnvelope, targetVersion int) (EventEnvelope, error) {
	return EventEnvelope{}, ErrNotImplemented
}

// ParseDecimalToCents parses a non-negative decimal currency string into exact
// integer cents with ZERO floating-point arithmetic.
//
// Examples: "19.95" -> 1995, "0.29" -> 29, "100" -> 10000, "19.5" -> 1950.
// Rejects blank strings, signs/negatives, >2 fractional digits, malformed dots,
// non-digit characters, and int64 overflow with ErrInvalidDecimal.
func ParseDecimalToCents(s string) (int64, error) {
	return 0, ErrNotImplemented
}

// DefaultOrderRegistry returns an UpcasterRegistry pre-wired with OrderPulse
// "order.created" upcasters:
//   - v1 -> v2: parses "amount_dollars" via ParseDecimalToCents into "amount_cents" (int64),
//     defaults "currency" to "USD" and "tenant_id" to "default" when absent, removes
//     "amount_dollars", and preserves all unknown extension keys.
//   - v2 -> v3: wraps "amount_cents" and "currency" into "money": {"cents": ..., "currency": ...},
//     defaults "shipping_tier" to "standard" when absent, removes "amount_cents" and "currency",
//     and preserves all unknown extension keys.
func DefaultOrderRegistry() *UpcasterRegistry {
	return NewUpcasterRegistry()
}

// ExpandContractAdapter implements expand-contract dual-read and dual-write
// transitions between legacy "customer" and new "customer_id" fields.
type ExpandContractAdapter struct{}

// DualReadCustomerID reads "customer_id" first, falling back to legacy
// "customer" if "customer_id" is absent or empty. Returns ErrMissingField if
// neither key yields a non-empty string.
func (ExpandContractAdapter) DualReadCustomerID(rec map[string]any) (string, error) {
	return "", ErrNotImplemented
}

// DualWriteCustomerID returns a deep-cloned map containing both "customer_id"
// and legacy "customer" set to id without mutating rec.
func (ExpandContractAdapter) DualWriteCustomerID(rec map[string]any, id string) map[string]any {
	return map[string]any{}
}
