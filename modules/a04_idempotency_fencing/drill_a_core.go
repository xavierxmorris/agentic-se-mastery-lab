package a04idempotency

import (
	"context"
	"errors"
)

var (
	// ErrNotImplemented is returned by unimplemented starter stubs.
	ErrNotImplemented = errors.New("a04: not implemented")
	// ErrBlankKey indicates a required identifier or payload hash was blank.
	ErrBlankKey = errors.New("a04: tenantID, key, and payloadHash must be non-blank")
	// ErrIdempotencyConflict indicates an idempotency key was reused with a different payload hash.
	ErrIdempotencyConflict = errors.New("a04: idempotency key reused with different payload hash")
	// ErrOrderNotFound indicates the requested order does not exist.
	ErrOrderNotFound = errors.New("a04: order not found")
	// ErrStaleFence indicates a write carried a zero or superseded fencing token.
	ErrStaleFence = errors.New("a04: stale fencing token")
	// ErrVersionConflict indicates an optimistic CAS version mismatch.
	ErrVersionConflict = errors.New("a04: optimistic version conflict")
)

// ExecutionOutcome captures the result of an idempotent execution.
type ExecutionOutcome struct {
	Response []byte
	Replayed bool
}

// OrderState is an immutable snapshot of a fenced order record.
type OrderState struct {
	OrderID      string
	Status       string
	Version      int64
	CurrentFence uint64
}

// IdempotencyStore provides tenant-scoped, concurrency-safe single-flight
// idempotent execution with payload-hash conflict detection and defensive copying.
type IdempotencyStore struct{}

// NewIdempotencyStore constructs an empty concurrency-safe IdempotencyStore.
func NewIdempotencyStore() *IdempotencyStore {
	return &IdempotencyStore{}
}

// Execute runs fn at most once per (tenantID, key) on success.
//
// Contract:
//   - Rejects blank tenantID, key, or payloadHash with ErrBlankKey.
//   - Scopes entries by (tenantID, key) so distinct tenants never collide.
//   - Coalesces concurrent calls for the same in-flight (tenantID, key), respecting
//     waiter ctx.Done(), and returns ErrIdempotencyConflict if payloadHash mismatches.
//   - On completed replay with matching payloadHash, returns a defensive copy of
//     Response with Replayed: true; on mismatch, returns ErrIdempotencyConflict.
//   - On fn error, removes the in-flight entry and wakes waiters so retries can succeed.
func (s *IdempotencyStore) Execute(
	ctx context.Context,
	tenantID, key, payloadHash string,
	fn func(context.Context) ([]byte, error),
) (ExecutionOutcome, error) {
	_, _, _, _, _ = ctx, tenantID, key, payloadHash, fn
	return ExecutionOutcome{}, ErrNotImplemented
}

// FencedOrderStore manages order state transitions protected by both monotonic
// fencing tokens and optimistic compare-and-swap (CAS) versions.
type FencedOrderStore struct{}

// NewFencedOrderStore constructs an empty concurrency-safe FencedOrderStore.
func NewFencedOrderStore() *FencedOrderStore {
	return &FencedOrderStore{}
}

// CreateOrder creates a new order with Version = 1 and CurrentFence = 0.
func (s *FencedOrderStore) CreateOrder(orderID, initialStatus string) error {
	_, _ = orderID, initialStatus
	return ErrNotImplemented
}

// AcquireLease atomically increments and returns a strictly monotonic fencing
// token (1, 2, 3, ...) for orderID.
func (s *FencedOrderStore) AcquireLease(orderID, workerID string) (uint64, error) {
	_, _ = orderID, workerID
	return 0, ErrNotImplemented
}

// ApplyWrite validates fenceToken (rejecting 0 or < CurrentFence with ErrStaleFence)
// and expectedVersion (rejecting != Version with ErrVersionConflict), then advances
// Version by 1, updates Status, and returns the new version.
func (s *FencedOrderStore) ApplyWrite(
	orderID string,
	fenceToken uint64,
	expectedVersion int64,
	newStatus string,
) (int64, error) {
	_, _, _, _ = orderID, fenceToken, expectedVersion, newStatus
	return 0, ErrNotImplemented
}

// GetOrder returns the current OrderState snapshot or ErrOrderNotFound.
func (s *FencedOrderStore) GetOrder(orderID string) (OrderState, error) {
	_ = orderID
	return OrderState{}, ErrNotImplemented
}
