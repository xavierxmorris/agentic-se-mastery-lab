package a05outbox

import "context"

// Broker publishes outbox events to downstream fulfillment consumers.
type Broker interface {
	Publish(ctx context.Context, ev OutboxEvent) error
}

// FulfillmentPipeline wires TransactionalStore + WAL outbox relay + IdempotentInbox
// so orders and outbox events commit atomically without dual-write divergence,
// pending events survive broker outages and restarts, and incoming deliveries are
// deduplicated and applied monotonically.
type FulfillmentPipeline struct {
	store  *TransactionalStore
	inbox  *IdempotentInbox
	broker Broker
}

// NewFulfillmentPipeline creates a crash-safe FulfillmentPipeline backed by walPath and broker.
func NewFulfillmentPipeline(walPath string, broker Broker) (*FulfillmentPipeline, error) {
	if broker == nil {
		return nil, ErrInvalidEvent
	}
	store, err := OpenTransactionalStore(walPath)
	if err != nil {
		return nil, err
	}
	return &FulfillmentPipeline{
		store:  store,
		inbox:  NewIdempotentInbox(),
		broker: broker,
	}, nil
}

// SubmitOrder atomically persists order and event to the durable WAL outbox without
// performing a direct dual-write to the broker.
func (p *FulfillmentPipeline) SubmitOrder(ctx context.Context, order OrderRecord, event OutboxEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.store.CreateOrderWithOutbox(order, event, nil)
}

// FlushOutbox relays pending outbox events to the broker in Seq order, marking each
// event published in the WAL only after broker.Publish succeeds.
func (p *FulfillmentPipeline) FlushOutbox(ctx context.Context) (int, error) {
	return p.store.RelayPending(ctx, p.broker.Publish)
}

// HandleIncoming applies ev through the IdempotentInbox, suppressing duplicates
// and stale out-of-order AggregateVersion events.
func (p *FulfillmentPipeline) HandleIncoming(ev OutboxEvent, apply func(OutboxEvent) error) (bool, error) {
	return p.inbox.Process(ev, apply)
}

// OrderExists reports whether orderID has been durably committed.
func (p *FulfillmentPipeline) OrderExists(orderID string) bool {
	_, ok := p.store.GetOrder(orderID)
	return ok
}
