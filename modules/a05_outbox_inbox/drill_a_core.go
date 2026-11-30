package a05outbox

import (
	"context"
	"errors"
)

var (
	// ErrNotImplemented marks starter stubs that learners must implement in Drill A.
	ErrNotImplemented = errors.New("a05outbox: not implemented")
	// ErrDuplicateOrder is returned when attempting to commit an OrderID that already exists.
	ErrDuplicateOrder = errors.New("a05outbox: duplicate order")
	// ErrInvalidEvent is returned when an order, outbox event, or callback fails validation.
	ErrInvalidEvent = errors.New("a05outbox: invalid event or order")
	// ErrInjectedCrash is used by crash-injection hooks to simulate abrupt failure before commit.
	ErrInjectedCrash = errors.New("a05outbox: injected crash")
)

// OrderRecord represents an OrderPulse order persisted atomically with its outbox event.
type OrderRecord struct {
	OrderID  string `json:"order_id"`
	TenantID string `json:"tenant_id"`
	Status   string `json:"status"`
	Version  int64  `json:"version"`
}

// OutboxEvent represents an event staged in the durable WAL outbox for reliable relay.
type OutboxEvent struct {
	EventID          string `json:"event_id"`
	Seq              uint64 `json:"seq"`
	AggregateID      string `json:"aggregate_id"`
	AggregateVersion int64  `json:"aggregate_version"`
	EventType        string `json:"event_type"`
	Payload          string `json:"payload"`
	Published        bool   `json:"published"`
}

// TransactionalStore persists orders and outbox events together in a crash-safe
// append-only JSONL write-ahead log (WAL).
type TransactionalStore struct {
	walPath string
}

// OpenTransactionalStore opens (or creates) the JSONL WAL at walPath and replays
// all complete commit and publication records into memory, ignoring any torn final line.
func OpenTransactionalStore(walPath string) (*TransactionalStore, error) {
	return nil, ErrNotImplemented
}

// CreateOrderWithOutbox validates the order and outbox event, rejects duplicate orders,
// executes beforeCommitHook (if non-nil) BEFORE persisting anything, and atomically
// writes one single-line WAL commit record (+ fsync) before updating in-memory state.
func (s *TransactionalStore) CreateOrderWithOutbox(
	order OrderRecord,
	event OutboxEvent,
	beforeCommitHook func() error,
) error {
	return ErrNotImplemented
}

// GetOrder returns the persisted OrderRecord for orderID, if present.
func (s *TransactionalStore) GetOrder(orderID string) (OrderRecord, bool) {
	return OrderRecord{}, false
}

// PendingOutbox returns all unpublished outbox events ordered by Seq ascending.
func (s *TransactionalStore) PendingOutbox() []OutboxEvent {
	return nil
}

// RelayPending publishes pending outbox events in Seq order. It durably records
// publication in the WAL and marks an event Published ONLY AFTER publish returns nil.
// If publish fails on event k, it returns the count published so far alongside the error
// while leaving event k pending for retry.
func (s *TransactionalStore) RelayPending(
	ctx context.Context,
	publish func(context.Context, OutboxEvent) error,
) (int, error) {
	return 0, ErrNotImplemented
}

// IdempotentInbox deduplicates events by EventID and enforces monotonic
// AggregateVersion progression per AggregateID.
type IdempotentInbox struct{}

// NewIdempotentInbox constructs an empty IdempotentInbox.
func NewIdempotentInbox() *IdempotentInbox {
	return &IdempotentInbox{}
}

// Process validates event, suppresses duplicate EventIDs and stale out-of-order
// versions (AggregateVersion <= lastVersion[AggregateID]), and invokes handler only
// for genuinely new monotonic events. State is marked processed ONLY if handler returns nil.
func (in *IdempotentInbox) Process(
	event OutboxEvent,
	handler func(OutboxEvent) error,
) (bool, error) {
	return false, ErrNotImplemented
}
