//go:build ignore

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
	ErrNotImplemented = errors.New("a05outbox: not implemented")
	ErrDuplicateOrder = errors.New("a05outbox: duplicate order")
	ErrInvalidEvent   = errors.New("a05outbox: invalid event or order")
	ErrInjectedCrash  = errors.New("a05outbox: injected crash")
)

type OrderRecord struct {
	OrderID  string `json:"order_id"`
	TenantID string `json:"tenant_id"`
	Status   string `json:"status"`
	Version  int64  `json:"version"`
}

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

type TransactionalStore struct {
	mu      sync.Mutex
	relayMu sync.Mutex
	walPath string
	orders  map[string]OrderRecord
	outbox  map[uint64]OutboxEvent
	nextSeq uint64
}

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
		return nil, err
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
			return nil, err
		}
		switch entry.Op {
		case "commit_order":
			if entry.Order == nil || entry.Event == nil {
				if idx == len(rawLines)-1 {
					truncatedTail = true
					break
				}
				return nil, ErrInvalidEvent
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
			}
		}
		if truncatedTail {
			break
		}
		validOffset += int64(len(raw))
	}
	if truncatedTail {
		if err := os.Truncate(walPath, validOffset); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *TransactionalStore) appendWAL(entry walEntry) error {
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line := append(raw, '\n')
	f, err := os.OpenFile(s.walPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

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

	// SEEDED MUTANT m1: mutates order state BEFORE beforeCommitHook runs,
	// leaving a half-written order with no outbox event when a crash occurs.
	s.orders[order.OrderID] = order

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

	s.outbox[seq] = event
	s.nextSeq = seq + 1
	return nil
}

func (s *TransactionalStore) GetOrder(orderID string) (OrderRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.orders[orderID]
	return rec, ok
}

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
		if err := s.appendWAL(walEntry{Op: "mark_published", EventID: ev.EventID, Seq: ev.Seq}); err != nil {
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

type IdempotentInbox struct {
	mu          sync.Mutex
	processed   map[string]struct{}
	lastVersion map[string]int64
}

func NewIdempotentInbox() *IdempotentInbox {
	return &IdempotentInbox{
		processed:   make(map[string]struct{}),
		lastVersion: make(map[string]int64),
	}
}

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
