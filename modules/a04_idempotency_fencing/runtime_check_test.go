package a04idempotency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRuntime_IdempotencyStore32GoroutineHammerAndImmutability(t *testing.T) {
	store := NewIdempotencyStore()
	const goroutines = 32
	original := []byte("orderpulse-receipt-payload-999")

	start := make(chan struct{})
	var (
		wg          sync.WaitGroup
		execCount   atomic.Int32
		freshCount  atomic.Int32
		replayCount atomic.Int32
	)
	errCh := make(chan error, goroutines)

	for i := range goroutines {
		id := i
		wg.Go(func() {
			<-start
			out, err := store.Execute(context.Background(), "tenant-hammer", "idem-hammer", "sha256:hammer", func(_ context.Context) ([]byte, error) {
				execCount.Add(1)
				time.Sleep(20 * time.Millisecond)
				return append([]byte(nil), original...), nil
			})
			if err != nil {
				errCh <- fmt.Errorf("goroutine %d: %w", id, err)
				return
			}
			if !bytes.Equal(out.Response, original) {
				errCh <- fmt.Errorf("goroutine %d: response %q != %q", id, out.Response, original)
				return
			}
			// Aggressively mutate returned slice to verify defensive copy isolation.
			for j := range out.Response {
				out.Response[j] = byte('0' + (id % 10))
			}
			if out.Replayed {
				replayCount.Add(1)
			} else {
				freshCount.Add(1)
			}
		})
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("hammer error: %v", err)
	}
	if got := execCount.Load(); got != 1 {
		t.Fatalf("fn executed %d times under 32-goroutine contention, want exactly 1", got)
	}
	if freshCount.Load() != 1 || replayCount.Load() != goroutines-1 {
		t.Fatalf("fresh=%d replayed=%d, want fresh=1 replayed=%d", freshCount.Load(), replayCount.Load(), goroutines-1)
	}

	// Verify cached response remained completely immutable despite 32 mutations.
	verifyOut, err := store.Execute(context.Background(), "tenant-hammer", "idem-hammer", "sha256:hammer", func(_ context.Context) ([]byte, error) {
		t.Fatal("cached replay unexpectedly executed fn")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("post-hammer replay failed: %v", err)
	}
	if !verifyOut.Replayed || !bytes.Equal(verifyOut.Response, original) {
		t.Fatalf("post-hammer cached bytes corrupted: got %q, want %q", verifyOut.Response, original)
	}
}

func TestRuntime_PaymentCoordinator32GoroutineHammer(t *testing.T) {
	idem := NewIdempotencyStore()
	orders := NewFencedOrderStore()
	coord := NewPaymentCoordinator(idem, orders)

	if err := orders.CreateOrder("ord-hammer-32", "AUTHORIZED"); err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}
	fence, err := orders.AcquireLease("ord-hammer-32", "leader-worker")
	if err != nil {
		t.Fatalf("AcquireLease failed: %v", err)
	}

	req := CaptureRequest{
		TenantID:        "tenant-pay",
		IdempotencyKey:  "cap-hammer-32",
		OrderID:         "ord-hammer-32",
		PayloadHash:     "sha256:capture-32",
		FenceToken:      fence,
		ExpectedVersion: 1,
	}

	const goroutines = 32
	start := make(chan struct{})
	var (
		wg          sync.WaitGroup
		chargeCount atomic.Int32
		freshCount  atomic.Int32
		replayCount atomic.Int32
	)
	errCh := make(chan error, goroutines)

	for i := range goroutines {
		id := i
		wg.Go(func() {
			<-start
			res, err := coord.Capture(context.Background(), req, func(_ context.Context) (string, error) {
				chargeCount.Add(1)
				time.Sleep(20 * time.Millisecond)
				return "rcpt-hammer-32", nil
			})
			if err != nil {
				errCh <- fmt.Errorf("goroutine %d: %w", id, err)
				return
			}
			if res.ReceiptID != "rcpt-hammer-32" || res.NewVersion != 2 {
				errCh <- fmt.Errorf("goroutine %d: unexpected result %+v", id, res)
				return
			}
			if res.Replayed {
				replayCount.Add(1)
			} else {
				freshCount.Add(1)
			}
		})
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("PaymentCoordinator hammer error: %v", err)
	}
	if got := chargeCount.Load(); got != 1 {
		t.Fatalf("chargeFn ran %d times under 32-goroutine hammer, want exactly 1", got)
	}
	if freshCount.Load() != 1 || replayCount.Load() != goroutines-1 {
		t.Fatalf("fresh=%d replayed=%d, want fresh=1 replayed=%d", freshCount.Load(), replayCount.Load(), goroutines-1)
	}

	state, err := orders.GetOrder("ord-hammer-32")
	if err != nil {
		t.Fatalf("GetOrder failed: %v", err)
	}
	if state.Status != "CAPTURED" || state.Version != 2 || state.CurrentFence != fence {
		t.Fatalf("final order state = %+v, want Status=CAPTURED Version=2 CurrentFence=%d", state, fence)
	}
}

func TestRuntime_StaleWorkerFenceRejectionAfterLeaseTakeover(t *testing.T) {
	idem := NewIdempotencyStore()
	orders := NewFencedOrderStore()
	coord := NewPaymentCoordinator(idem, orders)

	if err := orders.CreateOrder("ord-takeover", "AUTHORIZED"); err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}

	const workers = 16
	tokens := make([]uint64, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, workers)

	// Concurrently issue 16 leases and confirm strictly unique monotonic tokens 1..16.
	for i := range workers {
		idx := i
		wg.Go(func() {
			<-start
			tok, err := orders.AcquireLease("ord-takeover", fmt.Sprintf("worker-%02d", idx))
			if err != nil {
				errCh <- err
				return
			}
			tokens[idx] = tok
		})
	}
	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("AcquireLease failed: %v", err)
	}

	seen := make(map[uint64]bool, workers)
	var latestFence uint64
	for _, tok := range tokens {
		if tok < 1 || tok > workers {
			t.Fatalf("out-of-range fence token %d (expected 1..%d)", tok, workers)
		}
		if seen[tok] {
			t.Fatalf("duplicate fence token %d issued under concurrency", tok)
		}
		seen[tok] = true
		if tok > latestFence {
			latestFence = tok
		}
	}
	if latestFence != workers {
		t.Fatalf("latestFence = %d, want %d", latestFence, workers)
	}

	// Every stale worker (tokens 1..15) MUST be rejected by both FencedOrderStore and PaymentCoordinator.
	var staleCharges atomic.Int32
	for staleTok := uint64(1); staleTok < latestFence; staleTok++ {
		if _, err := orders.ApplyWrite("ord-takeover", staleTok, 1, "ZOMBIE"); !errors.Is(err, ErrStaleFence) {
			t.Fatalf("ApplyWrite(staleTok=%d) err = %v, want %v", staleTok, err, ErrStaleFence)
		}
		_, err := coord.Capture(context.Background(), CaptureRequest{
			TenantID:        "tenant-takeover",
			IdempotencyKey:  fmt.Sprintf("cap-stale-%d", staleTok),
			OrderID:         "ord-takeover",
			PayloadHash:     fmt.Sprintf("hash-%d", staleTok),
			FenceToken:      staleTok,
			ExpectedVersion: 1,
		}, func(_ context.Context) (string, error) {
			staleCharges.Add(1)
			return "stale-rcpt", nil
		})
		if !errors.Is(err, ErrStaleFence) {
			t.Fatalf("Capture(staleTok=%d) err = %v, want %v", staleTok, err, ErrStaleFence)
		}
	}
	if staleCharges.Load() != 0 {
		t.Fatalf("stale workers invoked chargeFn %d times, want 0", staleCharges.Load())
	}

	// Only the active lease holder (latestFence) succeeds.
	res, err := coord.Capture(context.Background(), CaptureRequest{
		TenantID:        "tenant-takeover",
		IdempotencyKey:  "cap-winner",
		OrderID:         "ord-takeover",
		PayloadHash:     "hash-winner",
		FenceToken:      latestFence,
		ExpectedVersion: 1,
	}, func(_ context.Context) (string, error) {
		return "rcpt-leader", nil
	})
	if err != nil {
		t.Fatalf("active lease holder Capture failed: %v", err)
	}
	if res.ReceiptID != "rcpt-leader" || res.NewVersion != 2 || res.Replayed {
		t.Fatalf("leader Capture result = %+v", res)
	}
}
