//go:build ignore

package a04idempotency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

var (
	ErrNotImplemented      = errors.New("a04: not implemented")
	ErrBlankKey            = errors.New("a04: tenantID, key, and payloadHash must be non-blank")
	ErrIdempotencyConflict = errors.New("a04: idempotency key reused with different payload hash")
	ErrOrderNotFound       = errors.New("a04: order not found")
	ErrStaleFence          = errors.New("a04: stale fencing token")
	ErrVersionConflict     = errors.New("a04: optimistic version conflict")
)

type ExecutionOutcome struct {
	Response []byte
	Replayed bool
}

type OrderState struct {
	OrderID      string
	Status       string
	Version      int64
	CurrentFence uint64
}

type completedEntry struct {
	payloadHash string
	response    []byte
}

type inFlightEntry struct {
	payloadHash string
	done        chan struct{}
	response    []byte
	err         error
}

type IdempotencyStore struct {
	mu        sync.Mutex
	completed map[string]completedEntry
	inFlight  map[string]*inFlightEntry
}

func NewIdempotencyStore() *IdempotencyStore {
	return &IdempotencyStore{
		completed: make(map[string]completedEntry),
		inFlight:  make(map[string]*inFlightEntry),
	}
}

// Mutant m3: keys the idempotency cache solely by key, omitting tenantID and
// causing cross-tenant collisions / data leakage.
func (s *IdempotencyStore) Execute(
	ctx context.Context,
	tenantID, key, payloadHash string,
	fn func(context.Context) ([]byte, error),
) (ExecutionOutcome, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(key) == "" || strings.TrimSpace(payloadHash) == "" {
		return ExecutionOutcome{}, ErrBlankKey
	}

	// BUG (m3): ignores tenantID when indexing completed and inFlight maps!
	lk := key

	s.mu.Lock()
	if s.completed == nil {
		s.completed = make(map[string]completedEntry)
	}
	if s.inFlight == nil {
		s.inFlight = make(map[string]*inFlightEntry)
	}

	if done, ok := s.completed[lk]; ok {
		s.mu.Unlock()
		if done.payloadHash != payloadHash {
			return ExecutionOutcome{}, ErrIdempotencyConflict
		}
		return ExecutionOutcome{
			Response: bytes.Clone(done.response),
			Replayed: true,
		}, nil
	}

	if flight, ok := s.inFlight[lk]; ok {
		s.mu.Unlock()
		if flight.payloadHash != payloadHash {
			return ExecutionOutcome{}, ErrIdempotencyConflict
		}
		select {
		case <-ctx.Done():
			return ExecutionOutcome{}, ctx.Err()
		case <-flight.done:
			if flight.err != nil {
				return ExecutionOutcome{}, flight.err
			}
			return ExecutionOutcome{
				Response: bytes.Clone(flight.response),
				Replayed: true,
			}, nil
		}
	}

	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return ExecutionOutcome{}, err
	}

	flight := &inFlightEntry{
		payloadHash: payloadHash,
		done:        make(chan struct{}),
	}
	s.inFlight[lk] = flight
	s.mu.Unlock()

	resp, err := fn(ctx)

	s.mu.Lock()
	delete(s.inFlight, lk)
	if err != nil {
		flight.err = err
		close(flight.done)
		s.mu.Unlock()
		return ExecutionOutcome{}, err
	}

	stored := bytes.Clone(resp)
	s.completed[lk] = completedEntry{
		payloadHash: payloadHash,
		response:    stored,
	}
	flight.response = stored
	close(flight.done)
	s.mu.Unlock()

	return ExecutionOutcome{
		Response: bytes.Clone(stored),
		Replayed: false,
	}, nil
}

type orderRecord struct {
	state OrderState
	owner string
}

type FencedOrderStore struct {
	mu     sync.RWMutex
	orders map[string]*orderRecord
}

func NewFencedOrderStore() *FencedOrderStore {
	return &FencedOrderStore{
		orders: make(map[string]*orderRecord),
	}
}

func (s *FencedOrderStore) CreateOrder(orderID, initialStatus string) error {
	if strings.TrimSpace(orderID) == "" || strings.TrimSpace(initialStatus) == "" {
		return ErrBlankKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.orders[orderID]; exists {
		return fmt.Errorf("a04: order %q already exists: %w", orderID, ErrVersionConflict)
	}
	s.orders[orderID] = &orderRecord{
		state: OrderState{
			OrderID:      orderID,
			Status:       initialStatus,
			Version:      1,
			CurrentFence: 0,
		},
	}
	return nil
}

func (s *FencedOrderStore) AcquireLease(orderID, workerID string) (uint64, error) {
	if strings.TrimSpace(orderID) == "" || strings.TrimSpace(workerID) == "" {
		return 0, ErrBlankKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.orders[orderID]
	if !ok {
		return 0, ErrOrderNotFound
	}
	rec.state.CurrentFence++
	rec.owner = workerID
	return rec.state.CurrentFence, nil
}

func (s *FencedOrderStore) ApplyWrite(
	orderID string,
	fenceToken uint64,
	expectedVersion int64,
	newStatus string,
) (int64, error) {
	if strings.TrimSpace(orderID) == "" || strings.TrimSpace(newStatus) == "" {
		return 0, ErrBlankKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.orders[orderID]
	if !ok {
		return 0, ErrOrderNotFound
	}
	if fenceToken == 0 || fenceToken < rec.state.CurrentFence {
		return 0, ErrStaleFence
	}
	if expectedVersion != rec.state.Version {
		return 0, ErrVersionConflict
	}
	if fenceToken > rec.state.CurrentFence {
		rec.state.CurrentFence = fenceToken
	}
	rec.state.Version++
	rec.state.Status = newStatus
	return rec.state.Version, nil
}

func (s *FencedOrderStore) GetOrder(orderID string) (OrderState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.orders[orderID]
	if !ok {
		return OrderState{}, ErrOrderNotFound
	}
	return rec.state, nil
}
