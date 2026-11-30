package a05outbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAcceptanceA_AtomicOrderAndOutboxCommit(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "orders.wal.jsonl")
	store, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("OpenTransactionalStore: %v", err)
	}

	// 1. Crash hook fires before commit: neither order nor outbox event may exist.
	ord1 := OrderRecord{OrderID: "ord-1", TenantID: "t-acme", Status: "CREATED", Version: 1}
	ev1 := OutboxEvent{EventID: "ev-1", AggregateID: "ord-1", AggregateVersion: 1, EventType: "order.created", Payload: `{"total":1200}`}
	err = store.CreateOrderWithOutbox(ord1, ev1, func() error {
		return ErrInjectedCrash
	})
	if !errors.Is(err, ErrInjectedCrash) {
		t.Fatalf("expected ErrInjectedCrash, got %v", err)
	}
	if _, ok := store.GetOrder("ord-1"); ok {
		t.Fatalf("order leaked into store despite beforeCommitHook crash")
	}
	if pending := store.PendingOutbox(); len(pending) != 0 {
		t.Fatalf("outbox leaked %d event(s) despite beforeCommitHook crash", len(pending))
	}

	// Reopening WAL after aborted commit must also observe zero leaked state.
	reopened, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("reopen after crash: %v", err)
	}
	if _, ok := reopened.GetOrder("ord-1"); ok {
		t.Fatalf("aborted order persisted in WAL after crash")
	}
	if len(reopened.PendingOutbox()) != 0 {
		t.Fatalf("aborted outbox event persisted in WAL after crash")
	}

	// 2. Clean commit persists order + outbox event together and rejects duplicates.
	if err := store.CreateOrderWithOutbox(ord1, ev1, nil); err != nil {
		t.Fatalf("CreateOrderWithOutbox valid: %v", err)
	}
	got, ok := store.GetOrder("ord-1")
	if !ok || got.OrderID != "ord-1" || got.TenantID != "t-acme" {
		t.Fatalf("GetOrder mismatch: got=%+v ok=%v", got, ok)
	}
	pending := store.PendingOutbox()
	if len(pending) != 1 || pending[0].EventID != "ev-1" || pending[0].Seq == 0 || pending[0].Published {
		t.Fatalf("unexpected pending outbox: %+v", pending)
	}

	// Duplicate order rejected without adding another outbox entry.
	evDup := OutboxEvent{EventID: "ev-dup", AggregateID: "ord-1", AggregateVersion: 2, EventType: "order.created", Payload: `{}`}
	if err := store.CreateOrderWithOutbox(ord1, evDup, nil); !errors.Is(err, ErrDuplicateOrder) {
		t.Fatalf("expected ErrDuplicateOrder, got %v", err)
	}
	if len(store.PendingOutbox()) != 1 {
		t.Fatalf("duplicate order polluted outbox: %+v", store.PendingOutbox())
	}

	// Invalid order / event validation.
	invalidCases := []struct {
		name string
		ord  OrderRecord
		ev   OutboxEvent
	}{
		{"blank order id", OrderRecord{OrderID: " ", TenantID: "t1", Status: "NEW", Version: 1}, evDup},
		{"blank tenant id", OrderRecord{OrderID: "ord-x", TenantID: "", Status: "NEW", Version: 1}, evDup},
		{"blank event id", OrderRecord{OrderID: "ord-x", TenantID: "t1", Status: "NEW", Version: 1}, OutboxEvent{EventID: "", AggregateID: "ord-x", AggregateVersion: 1, EventType: "e"}},
		{"blank aggregate id", OrderRecord{OrderID: "ord-x", TenantID: "t1", Status: "NEW", Version: 1}, OutboxEvent{EventID: "ev-x", AggregateID: " ", AggregateVersion: 1, EventType: "e"}},
		{"zero aggregate version", OrderRecord{OrderID: "ord-x", TenantID: "t1", Status: "NEW", Version: 1}, OutboxEvent{EventID: "ev-x", AggregateID: "ord-x", AggregateVersion: 0, EventType: "e"}},
	}
	for _, tc := range invalidCases {
		if err := store.CreateOrderWithOutbox(tc.ord, tc.ev, nil); !errors.Is(err, ErrInvalidEvent) {
			t.Errorf("%s: expected ErrInvalidEvent, got %v", tc.name, err)
		}
	}
}

func TestAcceptanceA_RelayPendingDurableOrderingAndRetry(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "relay.wal.jsonl")
	store, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("OpenTransactionalStore: %v", err)
	}

	for i, id := range []string{"ord-1", "ord-2", "ord-3"} {
		ord := OrderRecord{OrderID: id, TenantID: "t-1", Status: "CREATED", Version: 1}
		ev := OutboxEvent{
			EventID:          "ev-" + id,
			AggregateID:      id,
			AggregateVersion: int64(i + 1),
			EventType:        "order.created",
			Payload:          `{"ok":true}`,
		}
		if err := store.CreateOrderWithOutbox(ord, ev, nil); err != nil {
			t.Fatalf("CreateOrderWithOutbox %s: %v", id, err)
		}
	}

	// Simulate broker failure on the 2nd event: 1st must be durably marked published, 2nd & 3rd stay pending.
	brokerErr := errors.New("broker timeout")
	var delivered []string
	n, err := store.RelayPending(context.Background(), func(ctx context.Context, ev OutboxEvent) error {
		if ev.EventID == "ev-ord-2" {
			return brokerErr
		}
		delivered = append(delivered, ev.EventID)
		return nil
	})
	if !errors.Is(err, brokerErr) {
		t.Fatalf("expected brokerErr, got %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 published before failure, got %d", n)
	}
	if len(delivered) != 1 || delivered[0] != "ev-ord-1" {
		t.Fatalf("unexpected delivered order: %v", delivered)
	}

	pending := store.PendingOutbox()
	if len(pending) != 2 || pending[0].EventID != "ev-ord-2" || pending[1].EventID != "ev-ord-3" {
		t.Fatalf("expected ev-ord-2 and ev-ord-3 pending in Seq order, got %+v", pending)
	}

	// Reopen WAL from disk: durable publication of ev-ord-1 and pending status of 2 & 3 must survive restart!
	reopened, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("reopen WAL: %v", err)
	}
	pendingAfterRestart := reopened.PendingOutbox()
	if len(pendingAfterRestart) != 2 || pendingAfterRestart[0].EventID != "ev-ord-2" || pendingAfterRestart[1].EventID != "ev-ord-3" {
		t.Fatalf("pending outbox after restart mismatch: %+v", pendingAfterRestart)
	}

	// Retry relay: remaining 2 events publish in Seq order and outbox drains to 0.
	n2, err := reopened.RelayPending(context.Background(), func(ctx context.Context, ev OutboxEvent) error {
		delivered = append(delivered, ev.EventID)
		return nil
	})
	if err != nil || n2 != 2 {
		t.Fatalf("retry relay expected (2, nil), got (%d, %v)", n2, err)
	}
	if len(reopened.PendingOutbox()) != 0 {
		t.Fatalf("expected 0 pending after full relay, got %d", len(reopened.PendingOutbox()))
	}
	want := []string{"ev-ord-1", "ev-ord-2", "ev-ord-3"}
	for i := range want {
		if delivered[i] != want[i] {
			t.Fatalf("delivered[%d] = %q, want %q (all=%v)", i, delivered[i], want[i], delivered)
		}
	}
}

func TestAcceptanceA_WALRecoveryIgnoresTornTail(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "torn.wal.jsonl")
	store, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("OpenTransactionalStore: %v", err)
	}
	ord := OrderRecord{OrderID: "ord-safe", TenantID: "t1", Status: "CREATED", Version: 1}
	ev := OutboxEvent{EventID: "ev-safe", AggregateID: "ord-safe", AggregateVersion: 1, EventType: "order.created", Payload: `{}`}
	if err := store.CreateOrderWithOutbox(ord, ev, nil); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// Append a simulated truncated JSON fragment representing a power cut mid-write.
	f, err := os.OpenFile(wal, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal for torn tail: %v", err)
	}
	if _, err := f.WriteString(`{"op":"commit_order","order":{"order_id":"ord-half`); err != nil {
		_ = f.Close()
		t.Fatalf("write torn tail: %v", err)
	}
	_ = f.Close()

	reopened, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("OpenTransactionalStore should ignore torn tail, got: %v", err)
	}
	if _, ok := reopened.GetOrder("ord-safe"); !ok {
		t.Fatalf("lost committed order during torn-tail recovery")
	}
	if _, ok := reopened.GetOrder("ord-half"); ok {
		t.Fatalf("torn partial order should not exist")
	}
	if len(reopened.PendingOutbox()) != 1 {
		t.Fatalf("expected 1 committed pending event, got %d", len(reopened.PendingOutbox()))
	}
}

func TestAcceptanceA_IdempotentInboxDedupMonotonicAndRetryOnHandlerFailure(t *testing.T) {
	inbox := NewIdempotentInbox()

	// Validation
	if _, err := inbox.Process(OutboxEvent{EventID: "", AggregateID: "a1", AggregateVersion: 1}, func(OutboxEvent) error { return nil }); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("expected ErrInvalidEvent for blank EventID, got %v", err)
	}
	if _, err := inbox.Process(OutboxEvent{EventID: "e1", AggregateID: " ", AggregateVersion: 1}, func(OutboxEvent) error { return nil }); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("expected ErrInvalidEvent for blank AggregateID, got %v", err)
	}

	// Handler failure must NOT mark event processed so retry succeeds later.
	ev1 := OutboxEvent{EventID: "ev-1", AggregateID: "ord-1", AggregateVersion: 1, EventType: "order.created"}
	transientErr := errors.New("db busy")
	calls := 0
	applied, err := inbox.Process(ev1, func(OutboxEvent) error {
		calls++
		return transientErr
	})
	if applied || !errors.Is(err, transientErr) {
		t.Fatalf("expected (false, transientErr), got (%v, %v)", applied, err)
	}

	// Retry same event now succeeds.
	applied, err = inbox.Process(ev1, func(OutboxEvent) error {
		calls++
		return nil
	})
	if !applied || err != nil || calls != 2 {
		t.Fatalf("retry expected applied=true, err=nil, calls=2; got (%v, %v, %d)", applied, err, calls)
	}

	// Exact duplicate delivery must be ignored without invoking handler.
	applied, err = inbox.Process(ev1, func(OutboxEvent) error {
		calls++
		return nil
	})
	if applied || err != nil || calls != 2 {
		t.Fatalf("duplicate must be ignored: got applied=%v err=%v calls=%d", applied, err, calls)
	}

	// Newer version v3 applies cleanly.
	ev3 := OutboxEvent{EventID: "ev-3", AggregateID: "ord-1", AggregateVersion: 3, EventType: "order.shipped"}
	applied, err = inbox.Process(ev3, func(OutboxEvent) error {
		calls++
		return nil
	})
	if !applied || err != nil || calls != 3 {
		t.Fatalf("v3 expected applied=true, calls=3; got (%v, %v, %d)", applied, err, calls)
	}

	// Stale out-of-order version v2 with distinct EventID must NOT invoke handler or regress state.
	ev2Stale := OutboxEvent{EventID: "ev-2", AggregateID: "ord-1", AggregateVersion: 2, EventType: "order.paid"}
	applied, err = inbox.Process(ev2Stale, func(OutboxEvent) error {
		calls++
		return nil
	})
	if applied || err != nil || calls != 3 {
		t.Fatalf("stale v2 must not apply: got applied=%v err=%v calls=%d", applied, err, calls)
	}
}
