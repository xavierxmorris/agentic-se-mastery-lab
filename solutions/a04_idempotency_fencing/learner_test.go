package a04idempotency

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestIdempotencyRejectsPayloadHashMismatch(t *testing.T) {
	store := NewIdempotencyStore()
	var calls atomic.Int32

	first, err := store.Execute(context.Background(), "tenant-a", "pay-100", "sha256:aaa", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("rcpt-100"), nil
	})
	if err != nil {
		t.Fatalf("first Execute failed: %v", err)
	}
	if first.Replayed || string(first.Response) != "rcpt-100" {
		t.Fatalf("first outcome = %+v, want {Response:rcpt-100 Replayed:false}", first)
	}

	// Reusing the exact same (tenant, key) with a different payload hash MUST fail.
	_, err = store.Execute(context.Background(), "tenant-a", "pay-100", "sha256:bbb", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("rcpt-evil"), nil
	})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("mismatched payload hash err = %v, want %v", err, ErrIdempotencyConflict)
	}
	if calls.Load() != 1 {
		t.Fatalf("fn called %d times, want 1", calls.Load())
	}
}

func TestIdempotencyRetriesAfterTransientFailure(t *testing.T) {
	store := NewIdempotencyStore()
	errTransient := errors.New("stripe 503 service unavailable")
	var attempts atomic.Int32

	_, err := store.Execute(context.Background(), "tenant-a", "pay-retry", "sha256:retry", func(_ context.Context) ([]byte, error) {
		attempts.Add(1)
		return nil, errTransient
	})
	if !errors.Is(err, errTransient) {
		t.Fatalf("first attempt err = %v, want %v", err, errTransient)
	}

	// Subsequent retry with the same key MUST re-execute fn rather than replaying the error.
	second, err := store.Execute(context.Background(), "tenant-a", "pay-retry", "sha256:retry", func(_ context.Context) ([]byte, error) {
		attempts.Add(1)
		return []byte("rcpt-recovered"), nil
	})
	if err != nil {
		t.Fatalf("retry Execute failed: %v (key was poisoned by transient error)", err)
	}
	if second.Replayed {
		t.Fatal("recovery attempt must have Replayed=false")
	}
	if string(second.Response) != "rcpt-recovered" {
		t.Fatalf("recovery response = %q, want %q", second.Response, "rcpt-recovered")
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
}

func TestIdempotencyIsolatesTenantsWithSameKey(t *testing.T) {
	store := NewIdempotencyStore()
	var calls atomic.Int32

	outA, err := store.Execute(context.Background(), "tenant-alpha", "shared-key", "hash-alpha", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("alpha-receipt"), nil
	})
	if err != nil {
		t.Fatalf("tenant-alpha Execute failed: %v", err)
	}
	if outA.Replayed || string(outA.Response) != "alpha-receipt" {
		t.Fatalf("tenant-alpha outcome = %+v", outA)
	}

	// Different tenant using the identical key MUST NOT collide or replay tenant-alpha's data.
	outB, err := store.Execute(context.Background(), "tenant-beta", "shared-key", "hash-beta", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("beta-receipt"), nil
	})
	if err != nil {
		t.Fatalf("tenant-beta Execute failed (cross-tenant collision): %v", err)
	}
	if outB.Replayed {
		t.Fatal("tenant-beta first call must not be marked Replayed")
	}
	if string(outB.Response) != "beta-receipt" {
		t.Fatalf("tenant-beta response = %q, want %q", outB.Response, "beta-receipt")
	}
	if calls.Load() != 2 {
		t.Fatalf("fn called %d times across 2 tenants, want 2", calls.Load())
	}
}

func TestFencedOrderStoreRejectsStaleFenceToken(t *testing.T) {
	orders := NewFencedOrderStore()
	if err := orders.CreateOrder("ord-900", "PENDING"); err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}

	fence1, err := orders.AcquireLease("ord-900", "worker-zombie")
	if err != nil {
		t.Fatalf("AcquireLease(worker-zombie) failed: %v", err)
	}
	fence2, err := orders.AcquireLease("ord-900", "worker-fresh")
	if err != nil {
		t.Fatalf("AcquireLease(worker-fresh) failed: %v", err)
	}
	if fence2 <= fence1 {
		t.Fatalf("fencing tokens not strictly monotonic: fence1=%d fence2=%d", fence1, fence2)
	}

	// Zombie worker holds fence1 while order is still at Version=1; store MUST reject stale fence!
	_, err = orders.ApplyWrite("ord-900", fence1, 1, "CAPTURED_BY_ZOMBIE")
	if !errors.Is(err, ErrStaleFence) {
		t.Fatalf("stale worker ApplyWrite err = %v, want %v", err, ErrStaleFence)
	}

	state, err := orders.GetOrder("ord-900")
	if err != nil {
		t.Fatalf("GetOrder failed: %v", err)
	}
	if state.Status != "PENDING" || state.Version != 1 {
		t.Fatalf("stale write mutated order state: %+v", state)
	}

	// Fresh worker with fence2 succeeds cleanly.
	newVer, err := orders.ApplyWrite("ord-900", fence2, 1, "CAPTURED")
	if err != nil {
		t.Fatalf("fresh worker ApplyWrite failed: %v", err)
	}
	if newVer != 2 {
		t.Fatalf("newVer = %d, want 2", newVer)
	}
}

func TestIdempotencyCoalescesSingleFlightAndDefensiveCopy(t *testing.T) {
	store := NewIdempotencyStore()
	const goroutines = 12

	release := make(chan struct{})
	entered := make(chan struct{})
	var calls atomic.Int32

	var wg sync.WaitGroup
	var replayedCount atomic.Int32
	var freshCount atomic.Int32
	errCh := make(chan error, goroutines)

	for i := range goroutines {
		wg.Go(func() {
			out, err := store.Execute(context.Background(), "tenant-sf", "key-sf", "hash-sf", func(_ context.Context) ([]byte, error) {
				if calls.Add(1) == 1 {
					close(entered)
				}
				<-release
				return []byte("immutable-payload"), nil
			})
			if err != nil {
				errCh <- err
				return
			}
			if !bytes.Equal(out.Response, []byte("immutable-payload")) {
				errCh <- errors.New("corrupted response payload")
				return
			}
			// Attempt to corrupt cached slice in-place.
			out.Response[0] = byte('A' + i)
			if out.Replayed {
				replayedCount.Add(1)
			} else {
				freshCount.Add(1)
			}
		})
	}

	<-entered
	close(release)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent Execute error: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("fn executed %d times under contention, want 1", calls.Load())
	}
	if freshCount.Load() != 1 || replayedCount.Load() != goroutines-1 {
		t.Fatalf("fresh=%d replayed=%d, want fresh=1 replayed=%d", freshCount.Load(), replayedCount.Load(), goroutines-1)
	}

	// Post-mutation replay MUST still return the untouched original bytes.
	check, err := store.Execute(context.Background(), "tenant-sf", "key-sf", "hash-sf", func(_ context.Context) ([]byte, error) {
		t.Fatal("cached replay should not call fn")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("replay Execute failed: %v", err)
	}
	if !check.Replayed || string(check.Response) != "immutable-payload" {
		t.Fatalf("post-mutation replay = %+v, cache was corrupted by caller mutation", check)
	}
}
