package a05outbox

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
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

type walEntry struct {
	Op      string       `json:"op"`
	Order   *OrderRecord `json:"order,omitzero"`
	Event   *OutboxEvent `json:"event,omitzero"`
	EventID string       `json:"event_id,omitzero"`
	Seq     uint64       `json:"seq,omitzero"`
}

// TransactionalStore persists orders and outbox events together in a crash-safe
// append-only JSONL write-ahead log (WAL).
type TransactionalStore struct {
	mu      sync.Mutex
	relayMu sync.Mutex
	walPath string
	orders  map[string]OrderRecord
	outbox  map[uint64]OutboxEvent
	nextSeq uint64
}

// OpenTransactionalStore opens (or creates) the JSONL WAL at walPath and replays
// all complete commit and publication records into memory, truncating any torn final line.
func OpenTransactionalStore(walPath string) (*TransactionalStore, error) {
	if strings.TrimSpace(walPath) == "" {
		return nil, ErrInvalidEvent
	}

	f, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("a05outbox: open wal: %w", err)
	}

	var rawLines [][]byte
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			rawLines = append(rawLines, line)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			_ = f.Close()
			return nil, fmt.Errorf("a05outbox: read wal: %w", readErr)
		}
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("a05outbox: close wal after replay: %w", err)
	}

	s := &TransactionalStore{
		walPath: walPath,
		orders:  make(map[string]OrderRecord),
		outbox:  make(map[uint64]OutboxEvent),
		nextSeq: 1,
	}

	var validOffset int64
	truncatedTail := false

	for idx, raw := range rawLines {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			validOffset += int64(len(raw))
			continue
		}

		var entry walEntry
		if err := json.Unmarshal(trimmed, &entry); err != nil {
			if idx == len(rawLines)-1 {
				truncatedTail = true
				break
			}
			return nil, fmt.Errorf("a05outbox: corrupt wal record at line %d: %w", idx+1, err)
		}

		switch entry.Op {
		case "commit_order":
			if entry.Order == nil || entry.Event == nil {
				if idx == len(rawLines)-1 {
					truncatedTail = true
					break
				}
				return nil, fmt.Errorf("a05outbox: incomplete commit record at line %d", idx+1)
			}
			s.orders[entry.Order.OrderID] = *entry.Order
			ev := *entry.Event
			s.outbox[ev.Seq] = ev
			if ev.Seq >= s.nextSeq {
				s.nextSeq = ev.Seq + 1
			}
		case "mark_published":
			if ev, ok := s.outbox[entry.Seq]; ok {
				ev.Published = true
				s.outbox[entry.Seq] = ev
			} else if entry.EventID != "" {
				for seq, candidate := range s.outbox {
					if candidate.EventID == entry.EventID {
						candidate.Published = true
						s.outbox[seq] = candidate
						break
					}
				}
			}
		default:
			if idx == len(rawLines)-1 {
				truncatedTail = true
				break
			}
			return nil, fmt.Errorf("a05outbox: unknown wal op %q at line %d", entry.Op, idx+1)
		}

		if truncatedTail {
			break
		}
		validOffset += int64(len(raw))
	}

	if truncatedTail {
		if err := os.Truncate(walPath, validOffset); err != nil {
			return nil, fmt.Errorf("a05outbox: truncate torn wal tail: %w", err)
		}
	}

	return s, nil
}

func (s *TransactionalStore) appendWAL(entry walEntry) error {
	raw, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("a05outbox: marshal wal entry: %w", err)
	}
	line := append(raw, '\n')

	f, err := os.OpenFile(s.walPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("a05outbox: open wal for append: %w", err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("a05outbox: write wal entry: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("a05outbox: sync wal: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("a05outbox: close wal: %w", err)
	}
	return nil
}

// CreateOrderWithOutbox validates the order and outbox event, rejects duplicate orders,
// executes beforeCommitHook (if non-nil) BEFORE persisting anything, and atomically
// writes one single-line WAL commit record (+ fsync) before updating in-memory state.
func (s *TransactionalStore) CreateOrderWithOutbox(
	order OrderRecord,
	event OutboxEvent,
	beforeCommitHook func() error,
) error {
	if strings.TrimSpace(order.OrderID) == "" ||
		strings.TrimSpace(order.TenantID) == "" ||
		strings.TrimSpace(event.EventID) == "" ||
		strings.TrimSpace(event.AggregateID) == "" ||
		strings.TrimSpace(event.EventType) == "" ||
		event.AggregateVersion < 1 {
		return ErrInvalidEvent
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.orders[order.OrderID]; exists {
		return ErrDuplicateOrder
	}

	if beforeCommitHook != nil {
		if err := beforeCommitHook(); err != nil {
			return err
		}
	}

	seq := s.nextSeq
	event.Seq = seq
	event.Published = false

	ordCopy := order
	evCopy := event
	if err := s.appendWAL(walEntry{
		Op:    "commit_order",
		Order: &ordCopy,
		Event: &evCopy,
	}); err != nil {
		return err
	}

	s.orders[order.OrderID] = order
	s.outbox[seq] = event
	s.nextSeq = seq + 1
	return nil
}

// GetOrder returns the persisted OrderRecord for orderID, if present.
func (s *TransactionalStore) GetOrder(orderID string) (OrderRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.orders[orderID]
	return rec, ok
}

// PendingOutbox returns all unpublished outbox events ordered by Seq ascending.
func (s *TransactionalStore) PendingOutbox() []OutboxEvent {
	s.mu.Lock()
	defer s.mu.Unlock()

	pending := make([]OutboxEvent, 0, len(s.outbox))
	for _, ev := range s.outbox {
		if !ev.Published {
			pending = append(pending, ev)
		}
	}
	slices.SortFunc(pending, func(a, b OutboxEvent) int {
		return cmp.Compare(a.Seq, b.Seq)
	})
	return pending
}

// RelayPending publishes pending outbox events in Seq order. It durably records
// publication in the WAL and marks an event Published ONLY AFTER publish returns nil.
// If publish fails on event k, it returns the count published so far alongside the error
// while leaving event k pending for retry.
func (s *TransactionalStore) RelayPending(
	ctx context.Context,
	publish func(context.Context, OutboxEvent) error,
) (int, error) {
	if publish == nil {
		return 0, ErrInvalidEvent
	}

	s.relayMu.Lock()
	defer s.relayMu.Unlock()

	pending := s.PendingOutbox()
	published := 0

	for _, ev := range pending {
		if err := ctx.Err(); err != nil {
			return published, err
		}
		if err := publish(ctx, ev); err != nil {
			return published, err
		}

		s.mu.Lock()
		if err := s.appendWAL(walEntry{
			Op:      "mark_published",
			EventID: ev.EventID,
			Seq:     ev.Seq,
		}); err != nil {
			s.mu.Unlock()
			return published, err
		}
		stored := s.outbox[ev.Seq]
		stored.Published = true
		s.outbox[ev.Seq] = stored
		s.mu.Unlock()

		published++
	}
	return published, nil
}

// IdempotentInbox deduplicates events by EventID and enforces monotonic
// AggregateVersion progression per AggregateID.
type IdempotentInbox struct {
	mu          sync.Mutex
	processed   map[string]struct{}
	lastVersion map[string]int64
}

// NewIdempotentInbox constructs an empty IdempotentInbox.
func NewIdempotentInbox() *IdempotentInbox {
	return &IdempotentInbox{
		processed:   make(map[string]struct{}),
		lastVersion: make(map[string]int64),
	}
}

// Process validates event, suppresses duplicate EventIDs and stale out-of-order
// versions (AggregateVersion <= lastVersion[AggregateID]), and invokes handler only
// for genuinely new monotonic events. State is marked processed ONLY if handler returns nil.
func (in *IdempotentInbox) Process(
	event OutboxEvent,
	handler func(OutboxEvent) error,
) (bool, error) {
	if strings.TrimSpace(event.EventID) == "" ||
		strings.TrimSpace(event.AggregateID) == "" ||
		event.AggregateVersion < 1 ||
		handler == nil {
		return false, ErrInvalidEvent
	}

	in.mu.Lock()
	defer in.mu.Unlock()

	if _, seen := in.processed[event.EventID]; seen {
		return false, nil
	}
	if last, ok := in.lastVersion[event.AggregateID]; ok && event.AggregateVersion <= last {
		in.processed[event.EventID] = struct{}{}
		return false, nil
	}

	if err := handler(event); err != nil {
		return false, err
	}

	in.processed[event.EventID] = struct{}{}
	in.lastVersion[event.AggregateID] = event.AggregateVersion
	return true, nil
}
