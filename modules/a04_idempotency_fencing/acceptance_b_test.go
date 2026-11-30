package a04idempotency

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcceptanceB_CaptureIdempotencyPayloadConflictAndTenantIsolation(t *testing.T) {
	idem := NewIdempotencyStore()
	orders := NewFencedOrderStore()
	coord := NewPaymentCoordinator(idem, orders)

	if err := orders.CreateOrder("ord-a", "AUTHORIZED"); err != nil {
		t.Fatalf("CreateOrder(ord-a) failed: %v", err)
	}
	if err := orders.CreateOrder("ord-b", "AUTHORIZED"); err != nil {
		t.Fatalf("CreateOrder(ord-b) failed: %v", err)
	}
	fenceA, err := orders.AcquireLease("ord-a", "w-a")
	if err != nil {
		t.Fatalf("AcquireLease(ord-a) failed: %v", err)
	}
	fenceB, err := orders.AcquireLease("ord-b", "w-b")
	if err != nil {
		t.Fatalf("AcquireLease(ord-b) failed: %v", err)
	}

	var chargeCalls atomic.Int32
	reqA := CaptureRequest{
		TenantID:        "tenant-a",
		IdempotencyKey:  "cap-001",
		OrderID:         "ord-a",
		PayloadHash:     "sha256:amount-50",
		FenceToken:      fenceA,
		ExpectedVersion: 1,
	}

	res1, err := coord.Capture(context.Background(), reqA, func(_ context.Context) (string, error) {
		chargeCalls.Add(1)
		return "rcpt-a-1", nil
	})
	if err != nil {
		t.Fatalf("first Capture failed: %v", err)
	}
	if res1.Replayed || res1.ReceiptID != "rcpt-a-1" || res1.NewVersion != 2 {
		t.Fatalf("res1 = %+v, want {ReceiptID:rcpt-a-1 Replayed:false NewVersion:2}", res1)
	}

	// Exact replay must return Replayed=true without charging again.
	res2, err := coord.Capture(context.Background(), reqA, func(_ context.Context) (string, error) {
		chargeCalls.Add(1)
		return "rcpt-duplicate", nil
	})
	if err != nil {
		t.Fatalf("replay Capture failed: %v", err)
	}
	if !res2.Replayed || res2.ReceiptID != "rcpt-a-1" || res2.NewVersion != 2 {
		t.Fatalf("res2 = %+v, want {ReceiptID:rcpt-a-1 Replayed:true NewVersion:2}", res2)
	}
	if chargeCalls.Load() != 1 {
		t.Fatalf("chargeFn called %d times, want 1", chargeCalls.Load())
	}

	// Same tenant + key with DIFFERENT PayloadHash must return ErrIdempotencyConflict.
	badHashReq := reqA
	badHashReq.PayloadHash = "sha256:amount-999"
	_, err = coord.Capture(context.Background(), badHashReq, func(_ context.Context) (string, error) {
		chargeCalls.Add(1)
		return "rcpt-evil", nil
	})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("payload mismatch Capture err = %v, want %v", err, ErrIdempotencyConflict)
	}

	// Different tenant using the same IdempotencyKey on its own order must succeed independently.
	reqB := CaptureRequest{
		TenantID:        "tenant-b",
		IdempotencyKey:  "cap-001",
		OrderID:         "ord-b",
		PayloadHash:     "sha256:amount-75",
		FenceToken:      fenceB,
		ExpectedVersion: 1,
	}
	resB, err := coord.Capture(context.Background(), reqB, func(_ context.Context) (string, error) {
		chargeCalls.Add(1)
		return "rcpt-b-1", nil
	})
	if err != nil {
		t.Fatalf("tenant-b Capture failed: %v", err)
	}
	if resB.Replayed || resB.ReceiptID != "rcpt-b-1" || resB.NewVersion != 2 {
		t.Fatalf("resB = %+v, want {ReceiptID:rcpt-b-1 Replayed:false NewVersion:2}", resB)
	}
	if chargeCalls.Load() != 2 {
		t.Fatalf("total chargeFn calls = %d, want 2", chargeCalls.Load())
	}
}

func TestAcceptanceB_CaptureRetryAfterTransientChargeError(t *testing.T) {
	idem := NewIdempotencyStore()
	orders := NewFencedOrderStore()
	coord := NewPaymentCoordinator(idem, orders)

	if err := orders.CreateOrder("ord-retry", "AUTHORIZED"); err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}
	fence, err := orders.AcquireLease("ord-retry", "w1")
	if err != nil {
		t.Fatalf("AcquireLease failed: %v", err)
	}

	req := CaptureRequest{
		TenantID:        "tenant-r",
		IdempotencyKey:  "cap-retry",
		OrderID:         "ord-retry",
		PayloadHash:     "sha256:retry",
		FenceToken:      fence,
		ExpectedVersion: 1,
	}
	errGateway := errors.New("psp temporary 504")

	_, err = coord.Capture(context.Background(), req, func(_ context.Context) (string, error) {
		return "", errGateway
	})
	if !errors.Is(err, errGateway) {
		t.Fatalf("first Capture err = %v, want %v", err, errGateway)
	}

	// Order must still be at Version=1 after failed charge.
	st, err := orders.GetOrder("ord-retry")
	if err != nil {
		t.Fatalf("GetOrder failed: %v", err)
	}
	if st.Version != 1 || st.Status != "AUTHORIZED" {
		t.Fatalf("order state mutated on failed charge: %+v", st)
	}

	// Retry MUST succeed (transient error must NOT be permanently cached).
	res, err := coord.Capture(context.Background(), req, func(_ context.Context) (string, error) {
		return "rcpt-recovered", nil
	})
	if err != nil {
		t.Fatalf("retry Capture failed (error was permanently cached): %v", err)
	}
	if res.Replayed || res.ReceiptID != "rcpt-recovered" || res.NewVersion != 2 {
		t.Fatalf("retry result = %+v", res)
	}
}

func TestAcceptanceB_CaptureRejectsStaleFenceAndVersionConflict(t *testing.T) {
	idem := NewIdempotencyStore()
	orders := NewFencedOrderStore()
	coord := NewPaymentCoordinator(idem, orders)

	if err := orders.CreateOrder("ord-fence", "AUTHORIZED"); err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}
	fence1, err := orders.AcquireLease("ord-fence", "zombie-worker")
	if err != nil {
		t.Fatalf("AcquireLease #1 failed: %v", err)
	}
	fence2, err := orders.AcquireLease("ord-fence", "active-worker")
	if err != nil {
		t.Fatalf("AcquireLease #2 failed: %v", err)
	}

	var chargeCalls atomic.Int32

	// Stale zombie worker MUST be rejected with ErrStaleFence BEFORE calling chargeFn.
	_, err = coord.Capture(context.Background(), CaptureRequest{
		TenantID:        "tenant-f",
		IdempotencyKey:  "cap-zombie",
		OrderID:         "ord-fence",
		PayloadHash:     "sha256:z",
		FenceToken:      fence1,
		ExpectedVersion: 1,
	}, func(_ context.Context) (string, error) {
		chargeCalls.Add(1)
		return "rcpt-zombie", nil
	})
	if !errors.Is(err, ErrStaleFence) {
		t.Fatalf("stale worker Capture err = %v, want %v", err, ErrStaleFence)
	}
	if chargeCalls.Load() != 0 {
		t.Fatalf("stale worker triggered chargeFn %d time(s), want 0", chargeCalls.Load())
	}

	// Wrong expectedVersion MUST be rejected with ErrVersionConflict BEFORE calling chargeFn.
	_, err = coord.Capture(context.Background(), CaptureRequest{
		TenantID:        "tenant-f",
		IdempotencyKey:  "cap-badver",
		OrderID:         "ord-fence",
		PayloadHash:     "sha256:v",
		FenceToken:      fence2,
		ExpectedVersion: 99,
	}, func(_ context.Context) (string, error) {
		chargeCalls.Add(1)
		return "rcpt-badver", nil
	})
	if !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("bad version Capture err = %v, want %v", err, ErrVersionConflict)
	}
	if chargeCalls.Load() != 0 {
		t.Fatalf("bad version triggered chargeFn %d time(s), want 0", chargeCalls.Load())
	}

	// Legitimate active worker with fence2 & ExpectedVersion=1 succeeds.
	res, err := coord.Capture(context.Background(), CaptureRequest{
		TenantID:        "tenant-f",
		IdempotencyKey:  "cap-valid",
		OrderID:         "ord-fence",
		PayloadHash:     "sha256:ok",
		FenceToken:      fence2,
		ExpectedVersion: 1,
	}, func(_ context.Context) (string, error) {
		chargeCalls.Add(1)
		return "rcpt-valid", nil
	})
	if err != nil {
		t.Fatalf("valid Capture failed: %v", err)
	}
	if res.ReceiptID != "rcpt-valid" || res.NewVersion != 2 || res.Replayed {
		t.Fatalf("valid Capture result = %+v", res)
	}
	if chargeCalls.Load() != 1 {
		t.Fatalf("chargeFn called %d times, want 1", chargeCalls.Load())
	}
}

func TestAcceptanceB_CaptureConcurrentDeduplication(t *testing.T) {
	idem := NewIdempotencyStore()
	orders := NewFencedOrderStore()
	coord := NewPaymentCoordinator(idem, orders)

	if err := orders.CreateOrder("ord-conc", "AUTHORIZED"); err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}
	fence, err := orders.AcquireLease("ord-conc", "worker-main")
	if err != nil {
		t.Fatalf("AcquireLease failed: %v", err)
	}

	req := CaptureRequest{
		TenantID:        "tenant-c",
		IdempotencyKey:  "cap-conc",
		OrderID:         "ord-conc",
		PayloadHash:     "sha256:conc",
		FenceToken:      fence,
		ExpectedVersion: 1,
	}

	const concurrency = 16
	start := make(chan struct{})
	var (
		wg          sync.WaitGroup
		chargeCalls atomic.Int32
		freshCount  atomic.Int32
		replayCount atomic.Int32
	)
	errCh := make(chan error, concurrency)

	for range concurrency {
		wg.Go(func() {
			<-start
			res, err := coord.Capture(context.Background(), req, func(_ context.Context) (string, error) {
				chargeCalls.Add(1)
				time.Sleep(15 * time.Millisecond)
				return "rcpt-once", nil
			})
			if err != nil {
				errCh <- err
				return
			}
			if res.ReceiptID != "rcpt-once" || res.NewVersion != 2 {
				errCh <- errors.New("unexpected capture result payload")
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
		t.Fatalf("concurrent Capture error: %v", err)
	}
	if chargeCalls.Load() != 1 {
		t.Fatalf("chargeFn ran %d times under concurrent hammer, want 1 (double charge!)", chargeCalls.Load())
	}
	if freshCount.Load() != 1 || replayCount.Load() != concurrency-1 {
		t.Fatalf("fresh=%d replayed=%d, want fresh=1 replayed=%d", freshCount.Load(), replayCount.Load(), concurrency-1)
	}
}
