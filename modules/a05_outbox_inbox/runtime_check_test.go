package a05outbox

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestRuntime_EndToEndCrashReloadAndMonotonicInbox(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "orderpulse.wal.jsonl")

	// Phase 1: Commit 5 orders cleanly + 1 crash-injected order that MUST leave zero trace.
	store1, err := OpenTransactionalStore(walPath)
	if err != nil {
		t.Fatalf("open store1: %v", err)
	}

	for i := 1; i <= 5; i++ {
		ordID := fmt.Sprintf("ord-%d", i)
		ord := OrderRecord{OrderID: ordID, TenantID: "tenant-alpha", Status: "CREATED", Version: 1}
		ev := OutboxEvent{
			EventID:          fmt.Sprintf("ev-%d-v1", i),
			AggregateID:      ordID,
			AggregateVersion: 1,
			EventType:        "order.created",
			Payload:          fmt.Sprintf(`{"order":%q,"amount_cents":%d}`, ordID, i*1000),
		}
		if err := store1.CreateOrderWithOutbox(ord, ev, nil); err != nil {
			t.Fatalf("commit %s: %v", ordID, err)
		}
	}

	// Inject crash before commit on ord-phantom: neither order nor outbox event may survive.
	phantomOrd := OrderRecord{OrderID: "ord-phantom", TenantID: "tenant-alpha", Status: "CREATED", Version: 1}
	phantomEv := OutboxEvent{EventID: "ev-phantom", AggregateID: "ord-phantom", AggregateVersion: 1, EventType: "order.created", Payload: `{}`}
	if err := store1.CreateOrderWithOutbox(phantomOrd, phantomEv, func() error { return ErrInjectedCrash }); !errors.Is(err, ErrInjectedCrash) {
		t.Fatalf("expected ErrInjectedCrash, got %v", err)
	}

	// Phase 2: Relay starts, delivers first 2 events, then broker suffers an outage on #3.
	var brokerStream []OutboxEvent
	relayCount := 0
	outageErr := errors.New("network partition")
	n, err := store1.RelayPending(context.Background(), func(ctx context.Context, ev OutboxEvent) error {
		relayCount++
		if relayCount == 3 {
			return outageErr
		}
		brokerStream = append(brokerStream, ev)
		return nil
	})
	if !errors.Is(err, outageErr) || n != 2 {
		t.Fatalf("expected partial relay (2, outageErr), got (%d, %v)", n, err)
	}

	// Phase 3: Simulate abrupt process restart by reopening a fresh TransactionalStore on the same WAL.
	store2, err := OpenTransactionalStore(walPath)
	if err != nil {
		t.Fatalf("reopen store2: %v", err)
	}

	if _, ok := store2.GetOrder("ord-phantom"); ok {
		t.Fatalf("phantom order appeared after WAL reload")
	}
	for i := 1; i <= 5; i++ {
		if _, ok := store2.GetOrder(fmt.Sprintf("ord-%d", i)); !ok {
			t.Fatalf("committed order ord-%d missing after WAL reload", i)
		}
	}

	pending := store2.PendingOutbox()
	if len(pending) != 3 {
		t.Fatalf("expected 3 pending events after reload, got %d", len(pending))
	}

	// Phase 4: Broker recovers; finish relaying remaining 3 events.
	n2, err := store2.RelayPending(context.Background(), func(ctx context.Context, ev OutboxEvent) error {
		brokerStream = append(brokerStream, ev)
		return nil
	})
	if err != nil || n2 != 3 {
		t.Fatalf("recovery relay expected (3, nil), got (%d, %v)", n2, err)
	}
	if len(store2.PendingOutbox()) != 0 {
		t.Fatalf("expected 0 pending after full recovery, got %d", len(store2.PendingOutbox()))
	}
	if len(brokerStream) != 5 {
		t.Fatalf("expected exactly 5 relayed events (zero lost, zero phantom), got %d", len(brokerStream))
	}

	// Phase 5: Deliver relayed events into IdempotentInbox WITH deliberate duplicates and
	// out-of-order / reversed aggregate versions (v3 -> v1 -> v2 -> v3 duplicate).
	inbox := NewIdempotentInbox()
	appliedByOrder := make(map[string]int)
	latestVersion := make(map[string]int64)

	// First deliver a newer v3 update for ord-1 before its v1 event arrives!
	v3ForOrd1 := OutboxEvent{
		EventID:          "ev-1-v3",
		AggregateID:      "ord-1",
		AggregateVersion: 3,
		EventType:        "order.shipped",
		Payload:          `{"status":"SHIPPED"}`,
	}
	v2ForOrd1 := OutboxEvent{
		EventID:          "ev-1-v2",
		AggregateID:      "ord-1",
		AggregateVersion: 2,
		EventType:        "order.paid",
		Payload:          `{"status":"PAID"}`,
	}

	deliveries := []OutboxEvent{v3ForOrd1}
	deliveries = append(deliveries, brokerStream...) // contains ev-1-v1 (stale!) + ord-2..5 v1
	deliveries = append(deliveries, v2ForOrd1)       // stale for ord-1
	deliveries = append(deliveries, brokerStream...) // deliberate full duplicate replay!
	deliveries = append(deliveries, v3ForOrd1)       // duplicate v3

	for _, ev := range deliveries {
		_, err := inbox.Process(ev, func(e OutboxEvent) error {
			if prev, ok := latestVersion[e.AggregateID]; ok && e.AggregateVersion <= prev {
				t.Fatalf("monotonicity violated for %s: applied v%d after v%d", e.AggregateID, e.AggregateVersion, prev)
			}
			latestVersion[e.AggregateID] = e.AggregateVersion
			appliedByOrder[e.AggregateID]++
			return nil
		})
		if err != nil {
			t.Fatalf("inbox.Process(%s): %v", ev.EventID, err)
		}
	}

	if latestVersion["ord-1"] != 3 || appliedByOrder["ord-1"] != 1 {
		t.Fatalf("ord-1 expected monotonic version=3, applied=1; got version=%d applied=%d", latestVersion["ord-1"], appliedByOrder["ord-1"])
	}
	for i := 2; i <= 5; i++ {
		ordID := fmt.Sprintf("ord-%d", i)
		if latestVersion[ordID] != 1 || appliedByOrder[ordID] != 1 {
			t.Fatalf("%s expected exact-once version=1, applied=1; got version=%d applied=%d", ordID, latestVersion[ordID], appliedByOrder[ordID])
		}
	}
	if _, phantom := latestVersion["ord-phantom"]; phantom {
		t.Fatalf("phantom order reached inbox")
	}
}
