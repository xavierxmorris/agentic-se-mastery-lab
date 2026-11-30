package a05outbox

import (
	"context"
	"strings"
	"sync"
)

// Broker publishes outbox events to downstream fulfillment consumers.
type Broker interface {
	Publish(ctx context.Context, ev OutboxEvent) error
}

// FulfillmentPipeline coordinates order creation, outbox delivery, and incoming
// event application.
//
// DRILL B (AI-DIFF AUDIT):
// The implementation below looks clean and compiles, but hides three classic
// distributed-systems dual-write bugs commonly produced by coding agents:
//  1. SubmitOrder publishes to the broker directly BEFORE validating/persisting
//     the order (emitting phantom events when duplicates/invalid orders fail).
//  2. FlushOutbox marks events as published even when broker.Publish fails
//     (silently losing events during broker outages) and lacks durable WAL recovery.
//  3. HandleIncoming invokes apply directly without EventID deduplication or
//     AggregateVersion monotonicity enforcement.
//
// Audit and harden FulfillmentPipeline using TransactionalStore and IdempotentInbox.
type FulfillmentPipeline struct {
	mu      sync.Mutex
	walPath string
	broker  Broker
	orders  map[string]OrderRecord
	pending []OutboxEvent
	nextSeq uint64
}

// NewFulfillmentPipeline creates a FulfillmentPipeline backed by walPath and broker.
func NewFulfillmentPipeline(walPath string, broker Broker) (*FulfillmentPipeline, error) {
	if strings.TrimSpace(walPath) == "" || broker == nil {
		return nil, ErrInvalidEvent
	}
	return &FulfillmentPipeline{
		walPath: walPath,
		broker:  broker,
		orders:  make(map[string]OrderRecord),
		nextSeq: 1,
	}, nil
}

// SubmitOrder stores an order and queues its outbox event for delivery.
func (p *FulfillmentPipeline) SubmitOrder(ctx context.Context, order OrderRecord, event OutboxEvent) error {
	// BUG 1: Dual-write! Publishes to the broker before validating or persisting the order.
	if err := p.broker.Publish(ctx, event); err != nil {
		// Falls back to local queue on broker error, but still leaked/bypassed transactionality.
		p.mu.Lock()
		defer p.mu.Unlock()
		if _, exists := p.orders[order.OrderID]; exists {
			return ErrDuplicateOrder
		}
		event.Seq = p.nextSeq
		p.nextSeq++
		p.orders[order.OrderID] = order
		p.pending = append(p.pending, event)
		return nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.TrimSpace(order.OrderID) == "" || strings.TrimSpace(event.EventID) == "" {
		return ErrInvalidEvent
	}
	if _, exists := p.orders[order.OrderID]; exists {
		return ErrDuplicateOrder
	}
	p.orders[order.OrderID] = order
	return nil
}

// FlushOutbox attempts to deliver all pending outbox events to the broker.
func (p *FulfillmentPipeline) FlushOutbox(ctx context.Context) (int, error) {
	p.mu.Lock()
	batch := p.pending
	// BUG 2: Clears pending queue before verifying broker.Publish succeeded!
	p.pending = nil
	p.mu.Unlock()

	published := 0
	for _, ev := range batch {
		if err := p.broker.Publish(ctx, ev); err != nil {
			return published, err
		}
		published++
	}
	return published, nil
}

// HandleIncoming applies an incoming fulfillment event.
func (p *FulfillmentPipeline) HandleIncoming(ev OutboxEvent, apply func(OutboxEvent) error) (bool, error) {
	if apply == nil {
		return false, ErrInvalidEvent
	}
	// BUG 3: No EventID deduplication and no AggregateVersion monotonicity guard!
	if err := apply(ev); err != nil {
		return false, err
	}
	return true, nil
}

// OrderExists reports whether orderID has been persisted.
func (p *FulfillmentPipeline) OrderExists(orderID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.orders[orderID]
	return ok
}
