package a04idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// CaptureRequest describes an idempotent, fenced payment capture attempt.
type CaptureRequest struct {
	TenantID        string
	IdempotencyKey  string
	OrderID         string
	PayloadHash     string
	FenceToken      uint64
	ExpectedVersion int64
}

// CaptureResult reports the receipt and new order version produced by Capture.
type CaptureResult struct {
	ReceiptID  string
	Replayed   bool
	NewVersion int64
}

type captureRecord struct {
	ReceiptID  string `json:"receipt_id"`
	NewVersion int64  `json:"new_version"`
}

// PaymentCoordinator coordinates idempotent payment capture against a fenced
// order store without double-charging, caching transient errors, or bypassing fences.
type PaymentCoordinator struct {
	idem   *IdempotencyStore
	orders *FencedOrderStore
}

// NewPaymentCoordinator constructs a PaymentCoordinator backed by idem and orders.
func NewPaymentCoordinator(idem *IdempotencyStore, orders *FencedOrderStore) *PaymentCoordinator {
	return &PaymentCoordinator{
		idem:   idem,
		orders: orders,
	}
}

// Capture delegates single-flight deduplication and payload-conflict checks to
// IdempotencyStore, pre-validates order fence/version so stale workers never
// trigger chargeFn, and commits the state transition via FencedOrderStore.ApplyWrite.
func (p *PaymentCoordinator) Capture(
	ctx context.Context,
	req CaptureRequest,
	chargeFn func(context.Context) (string, error),
) (CaptureResult, error) {
	if p == nil || p.idem == nil || p.orders == nil {
		return CaptureResult{}, errors.New("a04: payment coordinator is not initialized")
	}
	if strings.TrimSpace(req.OrderID) == "" {
		return CaptureResult{}, ErrBlankKey
	}

	outcome, err := p.idem.Execute(ctx, req.TenantID, req.IdempotencyKey, req.PayloadHash, func(execCtx context.Context) ([]byte, error) {
		// Pre-validate lease fence & CAS version before invoking external chargeFn
		// so stale zombie workers never charge a customer's payment method.
		state, err := p.orders.GetOrder(req.OrderID)
		if err != nil {
			return nil, err
		}
		if req.FenceToken == 0 || req.FenceToken < state.CurrentFence {
			return nil, ErrStaleFence
		}
		if req.ExpectedVersion != state.Version {
			return nil, ErrVersionConflict
		}

		receiptID, err := chargeFn(execCtx)
		if err != nil {
			return nil, err
		}

		// Commit atomically under the exact caller-supplied fence & expected version
		// to close any TOCTOU window during chargeFn execution.
		newVer, err := p.orders.ApplyWrite(req.OrderID, req.FenceToken, req.ExpectedVersion, "CAPTURED")
		if err != nil {
			return nil, err
		}

		encoded, err := json.Marshal(captureRecord{
			ReceiptID:  receiptID,
			NewVersion: newVer,
		})
		if err != nil {
			return nil, fmt.Errorf("a04: marshal capture record: %w", err)
		}
		return encoded, nil
	})
	if err != nil {
		return CaptureResult{}, err
	}

	var rec captureRecord
	if err := json.Unmarshal(outcome.Response, &rec); err != nil {
		return CaptureResult{}, fmt.Errorf("a04: unmarshal capture record: %w", err)
	}
	return CaptureResult{
		ReceiptID:  rec.ReceiptID,
		Replayed:   outcome.Replayed,
		NewVersion: rec.NewVersion,
	}, nil
}
