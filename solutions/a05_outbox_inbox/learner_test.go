package a05outbox

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestCreateOrderCrashLeavesNoPartialState(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "crash.wal.jsonl")
	store, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("OpenTransactionalStore: %v", err)
	}

	ord := OrderRecord{OrderID: "ord-crash", TenantID: "t-1", Status: "CREATED", Version: 1}
	ev := OutboxEvent{EventID: "ev-crash", AggregateID: "ord-crash", AggregateVersion: 1, EventType: "order.created", Payload: `{}`}

	err = store.CreateOrderWithOutbox(ord, ev, func() error { return ErrInjectedCrash })
	if !errors.Is(err, ErrInjectedCrash) {
		t.Fatalf("expected ErrInjectedCrash, got %v", err)
	}
	if _, ok := store.GetOrder("ord-crash"); ok {
		t.Fatalf("order committed despite beforeCommitHook failure (kills m1)")
	}
	if len(store.PendingOutbox()) != 0 {
		t.Fatalf("outbox entry leaked despite beforeCommitHook failure")
	}

	// Verify retrying the same order after the crash succeeds (was not poisoned by partial write).
	if err := store.CreateOrderWithOutbox(ord, ev, nil); err != nil {
		t.Fatalf("retry CreateOrderWithOutbox after aborted crash should succeed, got %v", err)
	}
}

func TestRelayPendingRetainsEventOnBrokerFailure(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "relay.wal.jsonl")
	store, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("OpenTransactionalStore: %v", err)
	}

	for _, id := range []string{"ord-1", "ord-2"} {
		ord := OrderRecord{OrderID: id, TenantID: "t-1", Status: "CREATED", Version: 1}
		ev := OutboxEvent{EventID: "ev-" + id, AggregateID: id, AggregateVersion: 1, EventType: "order.created", Payload: `{}`}
		if err := store.CreateOrderWithOutbox(ord, ev, nil); err != nil {
			t.Fatalf("commit %s: %v", id, err)
		}
	}

	brokerDown := errors.New("broker down")
	n, err := store.RelayPending(context.Background(), func(ctx context.Context, ev OutboxEvent) error {
		if ev.EventID == "ev-ord-2" {
			return brokerDown
		}
		return nil
	})
	if !errors.Is(err, brokerDown) || n != 1 {
		t.Fatalf("expected (1, brokerDown), got (%d, %v)", n, err)
	}

	// Failed event MUST remain pending in memory and after WAL reopen (kills m2).
	pending := store.PendingOutbox()
	if len(pending) != 1 || pending[0].EventID != "ev-ord-2" {
		t.Fatalf("failed event was dropped instead of remaining pending: %+v", pending)
	}

	reopened, err := OpenTransactionalStore(wal)
	if err != nil {
		t.Fatalf("reopen wal: %v", err)
	}
	if got := reopened.PendingOutbox(); len(got) != 1 || got[0].EventID != "ev-ord-2" {
		t.Fatalf("reopened pending outbox lost failed event: %+v", got)
	}
}

func TestInboxSuppressesDuplicateEventID(t *testing.T) {
	inbox := NewIdempotentInbox()
	ev := OutboxEvent{EventID: "ev-dup-1", AggregateID: "ord-1", AggregateVersion: 1, EventType: "order.created"}

	execCount := 0
	applied, err := inbox.Process(ev, func(OutboxEvent) error {
		execCount++
		return nil
	})
	if !applied || err != nil || execCount != 1 {
		t.Fatalf("first delivery expected (true, nil, count=1), got (%v, %v, %d)", applied, err, execCount)
	}

	// Redeliver exact same EventID (kills m3).
	applied, err = inbox.Process(ev, func(OutboxEvent) error {
		execCount++
		return nil
	})
	if applied || err != nil || execCount != 1 {
		t.Fatalf("duplicate EventID executed handler twice: applied=%v err=%v count=%d", applied, err, execCount)
	}
}

func TestInboxRejectsStaleOutOfOrderVersion(t *testing.T) {
	inbox := NewIdempotentInbox()
	currentVersion := int64(0)
	execCount := 0

	apply := func(ev OutboxEvent) error {
		execCount++
		currentVersion = ev.AggregateVersion
		return nil
	}

	evNew := OutboxEvent{EventID: "ev-v3", AggregateID: "ord-9", AggregateVersion: 3, EventType: "order.shipped"}
	applied, err := inbox.Process(evNew, apply)
	if !applied || err != nil || currentVersion != 3 {
		t.Fatalf("v3 delivery failed: applied=%v err=%v ver=%d", applied, err, currentVersion)
	}

	// Deliver distinct EventID with older AggregateVersion (kills m4).
	evStale := OutboxEvent{EventID: "ev-v1", AggregateID: "ord-9", AggregateVersion: 1, EventType: "order.created"}
	applied, err = inbox.Process(evStale, apply)
	if applied || err != nil || currentVersion != 3 || execCount != 1 {
		t.Fatalf("stale v1 regressed aggregate state: applied=%v err=%v ver=%d count=%d", applied, err, currentVersion, execCount)
	}

	// Handler failure must remain retryable (not permanently suppressed).
	evV4 := OutboxEvent{EventID: "ev-v4", AggregateID: "ord-9", AggregateVersion: 4, EventType: "order.delivered"}
	transient := errors.New("temporary failure")
	if applied, err := inbox.Process(evV4, func(OutboxEvent) error { return transient }); applied || !errors.Is(err, transient) {
		t.Fatalf("expected transient failure propagation, got (%v, %v)", applied, err)
	}
	if applied, err := inbox.Process(evV4, apply); !applied || err != nil || currentVersion != 4 {
		t.Fatalf("retry after handler error failed: applied=%v err=%v ver=%d", applied, err, currentVersion)
	}
}
