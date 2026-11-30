package a05outbox

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

type spyBroker struct {
	mu        sync.Mutex
	failNext  bool
	published []OutboxEvent
}

func (b *spyBroker) Publish(ctx context.Context, ev OutboxEvent) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failNext {
		return errors.New("broker unavailable")
	}
	b.published = append(b.published, ev)
	return nil
}

func (b *spyBroker) setFail(v bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failNext = v
}

func (b *spyBroker) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.published)
}

func TestAcceptanceB_NoDualWritePhantomEventsOnRejectedOrder(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "pipeline.wal.jsonl")
	broker := &spyBroker{}
	p, err := NewFulfillmentPipeline(wal, broker)
	if err != nil {
		t.Fatalf("NewFulfillmentPipeline: %v", err)
	}

	ord := OrderRecord{OrderID: "ord-100", TenantID: "t-acme", Status: "CREATED", Version: 1}
	ev := OutboxEvent{EventID: "ev-100", AggregateID: "ord-100", AggregateVersion: 1, EventType: "order.created", Payload: `{}`}

	if err := p.SubmitOrder(context.Background(), ord, ev); err != nil {
		t.Fatalf("SubmitOrder first: %v", err)
	}
	// SubmitOrder must NOT dual-write directly to the broker before FlushOutbox.
	if broker.count() != 0 {
		t.Fatalf("dual-write detected: SubmitOrder published %d event(s) directly to broker", broker.count())
	}
	if !p.OrderExists("ord-100") {
		t.Fatalf("expected OrderExists(ord-100) == true")
	}

	// Submitting duplicate order must return ErrDuplicateOrder and publish ZERO phantom events.
	evDup := OutboxEvent{EventID: "ev-100-dup", AggregateID: "ord-100", AggregateVersion: 2, EventType: "order.created", Payload: `{}`}
	if err := p.SubmitOrder(context.Background(), ord, evDup); !errors.Is(err, ErrDuplicateOrder) {
		t.Fatalf("expected ErrDuplicateOrder, got %v", err)
	}
	if broker.count() != 0 {
		t.Fatalf("phantom event published on duplicate order: broker count = %d", broker.count())
	}

	// FlushOutbox relays exactly the 1 committed event.
	n, err := p.FlushOutbox(context.Background())
	if err != nil || n != 1 || broker.count() != 1 {
		t.Fatalf("FlushOutbox expected (1, nil, broker=1), got (%d, %v, broker=%d)", n, err, broker.count())
	}
}

func TestAcceptanceB_OutboxSurvivesBrokerOutageAndProcessRestart(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "outage.wal.jsonl")
	broker := &spyBroker{failNext: true}
	p, err := NewFulfillmentPipeline(wal, broker)
	if err != nil {
		t.Fatalf("NewFulfillmentPipeline: %v", err)
	}

	ord := OrderRecord{OrderID: "ord-200", TenantID: "t-beta", Status: "CREATED", Version: 1}
	ev := OutboxEvent{EventID: "ev-200", AggregateID: "ord-200", AggregateVersion: 1, EventType: "order.created", Payload: `{}`}
	if err := p.SubmitOrder(context.Background(), ord, ev); err != nil {
		t.Fatalf("SubmitOrder during outage must succeed locally: %v", err)
	}

	// Flush fails during outage; event must NOT be lost!
	n, err := p.FlushOutbox(context.Background())
	if err == nil || n != 0 {
		t.Fatalf("FlushOutbox during outage expected (0, err), got (%d, %v)", n, err)
	}

	// Simulate crash + restart on the same WAL path after broker recovers.
	broker.setFail(false)
	restarted, err := NewFulfillmentPipeline(wal, broker)
	if err != nil {
		t.Fatalf("restart NewFulfillmentPipeline: %v", err)
	}
	if !restarted.OrderExists("ord-200") {
		t.Fatalf("order ord-200 lost across restart")
	}

	n, err = restarted.FlushOutbox(context.Background())
	if err != nil || n != 1 || broker.count() != 1 {
		t.Fatalf("post-recovery FlushOutbox expected (1, nil, broker=1), got (%d, %v, broker=%d)", n, err, broker.count())
	}
}

func TestAcceptanceB_HandleIncomingDeduplicatesAndPreventsVersionRegression(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "inbox.wal.jsonl")
	broker := &spyBroker{}
	p, err := NewFulfillmentPipeline(wal, broker)
	if err != nil {
		t.Fatalf("NewFulfillmentPipeline: %v", err)
	}

	stateVersion := int64(0)
	appliedCount := 0
	apply := func(ev OutboxEvent) error {
		appliedCount++
		stateVersion = ev.AggregateVersion
		return nil
	}

	evV2 := OutboxEvent{EventID: "ev-v2", AggregateID: "ord-300", AggregateVersion: 2, EventType: "order.paid"}
	applied, err := p.HandleIncoming(evV2, apply)
	if !applied || err != nil || stateVersion != 2 || appliedCount != 1 {
		t.Fatalf("first apply mismatch: applied=%v err=%v ver=%d count=%d", applied, err, stateVersion, appliedCount)
	}

	// Duplicate delivery of ev-v2 must not re-invoke apply.
	applied, err = p.HandleIncoming(evV2, apply)
	if applied || err != nil || appliedCount != 1 {
		t.Fatalf("duplicate event was double-applied: applied=%v err=%v count=%d", applied, err, appliedCount)
	}

	// Stale older event ev-v1 must not regress stateVersion from 2 back to 1.
	evV1 := OutboxEvent{EventID: "ev-v1", AggregateID: "ord-300", AggregateVersion: 1, EventType: "order.created"}
	applied, err = p.HandleIncoming(evV1, apply)
	if applied || err != nil || stateVersion != 2 || appliedCount != 1 {
		t.Fatalf("stale event regressed state: applied=%v err=%v ver=%d count=%d", applied, err, stateVersion, appliedCount)
	}
}
