package a04idempotency

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcceptanceA_IdempotencyValidationAndDefensiveReplay(t *testing.T) {
	store := NewIdempotencyStore()

	cases := []struct {
		name        string
		tenantID    string
		key         string
		payloadHash string
	}{
		{"blank tenant", "", "k1", "h1"},
		{"whitespace tenant", "   ", "k1", "h1"},
		{"blank key", "t1", "", "h1"},
		{"whitespace key", "t1", "\t", "h1"},
		{"blank hash", "t1", "k1", ""},
		{"whitespace hash", "t1", "k1", " \n "},
	}
	for _, tc := range cases {
		_, err := store.Execute(context.Background(), tc.tenantID, tc.key, tc.payloadHash, func(_ context.Context) ([]byte, error) {
			t.Fatalf("%s: fn must not be invoked on invalid input", tc.name)
			return nil, nil
		})
		if !errors.Is(err, ErrBlankKey) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, ErrBlankKey)
		}
	}

	var calls atomic.Int32
	sourceBuf := []byte("receipt-001")
	first, err := store.Execute(context.Background(), "tenant-1", "idem-1", "sha256:abc", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return sourceBuf, nil
	})
	if err != nil {
		t.Fatalf("first Execute failed: %v", err)
	}
	if first.Replayed {
		t.Fatal("first Execute must return Replayed=false")
	}
	if string(first.Response) != "receipt-001" {
		t.Fatalf("first Response = %q, want %q", first.Response, "receipt-001")
	}

	// Mutate both sourceBuf and first.Response to prove defensive copying.
	sourceBuf[0] = 'X'
	first.Response[0] = 'Y'

	second, err := store.Execute(context.Background(), "tenant-1", "idem-1", "sha256:abc", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("should-not-run"), nil
	})
	if err != nil {
		t.Fatalf("replay Execute failed: %v", err)
	}
	if !second.Replayed {
		t.Fatal("replay Execute must return Replayed=true")
	}
	if string(second.Response) != "receipt-001" {
		t.Fatalf("replay Response = %q, want %q (store cache was mutated)", second.Response, "receipt-001")
	}
	if calls.Load() != 1 {
		t.Fatalf("fn called %d times, want 1", calls.Load())
	}

	second.Response[0] = 'Z'
	third, err := store.Execute(context.Background(), "tenant-1", "idem-1", "sha256:abc", func(_ context.Context) ([]byte, error) {
		t.Fatal("fn must not run on third replay")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("third Execute failed: %v", err)
	}
	if !third.Replayed || string(third.Response) != "receipt-001" {
		t.Fatalf("third Execute = %+v, want pristine receipt-001", third)
	}
}

func TestAcceptanceA_IdempotencyConflictAndTenantScoping(t *testing.T) {
	store := NewIdempotencyStore()
	var calls atomic.Int32

	_, err := store.Execute(context.Background(), "tenant-a", "order-42", "hash-100usd", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("charged-a"), nil
	})
	if err != nil {
		t.Fatalf("tenant-a Execute failed: %v", err)
	}

	// Same tenant + same key + different payload hash -> ErrIdempotencyConflict.
	_, err = store.Execute(context.Background(), "tenant-a", "order-42", "hash-999usd", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("evil"), nil
	})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("payload conflict err = %v, want %v", err, ErrIdempotencyConflict)
	}

	// Different tenant + same key -> completely isolated execution.
	outB, err := store.Execute(context.Background(), "tenant-b", "order-42", "hash-999usd", func(_ context.Context) ([]byte, error) {
		calls.Add(1)
		return []byte("charged-b"), nil
	})
	if err != nil {
		t.Fatalf("tenant-b Execute failed: %v", err)
	}
	if outB.Replayed || string(outB.Response) != "charged-b" {
		t.Fatalf("tenant-b outcome = %+v, want {Response:charged-b Replayed:false}", outB)
	}
	if calls.Load() != 2 {
		t.Fatalf("fn called %d times, want 2", calls.Load())
	}
}

func TestAcceptanceA_IdempotencyTransientErrorNotPoisoned(t *testing.T) {
	store := NewIdempotencyStore()
	errUpstream := errors.New("gateway timeout")
	var attempts atomic.Int32

	_, err := store.Execute(context.Background(), "tenant-1", "retry-key", "hash-1", func(_ context.Context) ([]byte, error) {
		attempts.Add(1)
		return nil, errUpstream
	})
	if !errors.Is(err, errUpstream) {
		t.Fatalf("first attempt err = %v, want %v", err, errUpstream)
	}

	// Second attempt after failure MUST execute fn and succeed.
	out, err := store.Execute(context.Background(), "tenant-1", "retry-key", "hash-1", func(_ context.Context) ([]byte, error) {
		attempts.Add(1)
		return []byte("ok-after-retry"), nil
	})
	if err != nil {
		t.Fatalf("retry Execute failed: %v", err)
	}
	if out.Replayed || string(out.Response) != "ok-after-retry" {
		t.Fatalf("retry outcome = %+v", out)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}

	// Third attempt replays the recovered result.
	replayed, err := store.Execute(context.Background(), "tenant-1", "retry-key", "hash-1", func(_ context.Context) ([]byte, error) {
		t.Fatal("fn must not run after recovery succeeded")
		return nil, nil
	})
	if err != nil || !replayed.Replayed || string(replayed.Response) != "ok-after-retry" {
		t.Fatalf("post-recovery replay = (%+v, %v)", replayed, err)
	}
}

func TestAcceptanceA_IdempotencySingleFlightAndWaiterCancel(t *testing.T) {
	store := NewIdempotencyStore()
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	var wg sync.WaitGroup
	var leaderOut ExecutionOutcome
	var leaderErr error
	wg.Go(func() {
		leaderOut, leaderErr = store.Execute(context.Background(), "t-sf", "k-sf", "hash-good", func(_ context.Context) ([]byte, error) {
			calls.Add(1)
			close(entered)
			<-release
			return []byte("single-flight-ok"), nil
		})
	})

	<-entered

	// 1. Conflicting in-flight payloadHash MUST fail immediately with ErrIdempotencyConflict.
	_, conflictErr := store.Execute(context.Background(), "t-sf", "k-sf", "hash-mismatch", func(_ context.Context) ([]byte, error) {
		t.Fatal("conflicting waiter must not run fn")
		return nil, nil
	})
	if !errors.Is(conflictErr, ErrIdempotencyConflict) {
		t.Fatalf("in-flight conflict err = %v, want %v", conflictErr, ErrIdempotencyConflict)
	}

	// 2. Waiter whose ctx cancels MUST return ctx.Err() without blocking or breaking leader.
	waiterCtx, cancelWaiter := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelWaiter()
	_, waitCancelErr := store.Execute(waiterCtx, "t-sf", "k-sf", "hash-good", func(_ context.Context) ([]byte, error) {
		t.Fatal("canceled waiter must not run fn")
		return nil, nil
	})
	if !errors.Is(waitCancelErr, context.DeadlineExceeded) {
		t.Fatalf("canceled waiter err = %v, want %v", waitCancelErr, context.DeadlineExceeded)
	}

	// 3. Healthy coalesced waiter receives leader's outcome with Replayed=true.
	var coalescedOut ExecutionOutcome
	var coalescedErr error
	wg.Go(func() {
		coalescedOut, coalescedErr = store.Execute(context.Background(), "t-sf", "k-sf", "hash-good", func(_ context.Context) ([]byte, error) {
			t.Fatal("coalesced waiter must not run fn")
			return nil, nil
		})
	})

	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if leaderErr != nil || leaderOut.Replayed || !bytes.Equal(leaderOut.Response, []byte("single-flight-ok")) {
		t.Fatalf("leader = (%+v, %v)", leaderOut, leaderErr)
	}
	if coalescedErr != nil || !coalescedOut.Replayed || !bytes.Equal(coalescedOut.Response, []byte("single-flight-ok")) {
		t.Fatalf("coalesced = (%+v, %v)", coalescedOut, coalescedErr)
	}
	if calls.Load() != 1 {
		t.Fatalf("fn executed %d times, want 1", calls.Load())
	}
}

func TestAcceptanceA_FencedOrderStoreStateMachine(t *testing.T) {
	orders := NewFencedOrderStore()

	if _, err := orders.GetOrder("missing"); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("GetOrder(missing) err = %v, want %v", err, ErrOrderNotFound)
	}
	if _, err := orders.AcquireLease("missing", "w1"); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("AcquireLease(missing) err = %v, want %v", err, ErrOrderNotFound)
	}
	if _, err := orders.ApplyWrite("missing", 1, 1, "PAID"); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("ApplyWrite(missing) err = %v, want %v", err, ErrOrderNotFound)
	}

	if err := orders.CreateOrder("ord-1", "PENDING"); err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}
	st, err := orders.GetOrder("ord-1")
	if err != nil {
		t.Fatalf("GetOrder failed: %v", err)
	}
	if st.OrderID != "ord-1" || st.Status != "PENDING" || st.Version != 1 || st.CurrentFence != 0 {
		t.Fatalf("initial OrderState = %+v, want Version=1 CurrentFence=0 Status=PENDING", st)
	}

	// Zero fence token must always be rejected.
	if _, err := orders.ApplyWrite("ord-1", 0, 1, "CAPTURED"); !errors.Is(err, ErrStaleFence) {
		t.Fatalf("fence=0 err = %v, want %v", err, ErrStaleFence)
	}

	f1, err := orders.AcquireLease("ord-1", "worker-1")
	if err != nil || f1 != 1 {
		t.Fatalf("AcquireLease #1 = (%d, %v), want (1, nil)", f1, err)
	}
	f2, err := orders.AcquireLease("ord-1", "worker-2")
	if err != nil || f2 != 2 {
		t.Fatalf("AcquireLease #2 = (%d, %v), want (2, nil)", f2, err)
	}

	// Stale fence token must be rejected even with matching version.
	if _, err := orders.ApplyWrite("ord-1", f1, 1, "CAPTURED"); !errors.Is(err, ErrStaleFence) {
		t.Fatalf("stale fence err = %v, want %v", err, ErrStaleFence)
	}

	// Wrong expectedVersion must be rejected with ErrVersionConflict.
	if _, err := orders.ApplyWrite("ord-1", f2, 99, "CAPTURED"); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("wrong version err = %v, want %v", err, ErrVersionConflict)
	}

	// Valid fence and expectedVersion advances version to 2.
	newVer, err := orders.ApplyWrite("ord-1", f2, 1, "CAPTURED")
	if err != nil || newVer != 2 {
		t.Fatalf("valid ApplyWrite = (%d, %v), want (2, nil)", newVer, err)
	}

	// Re-applying with old expectedVersion=1 must fail with ErrVersionConflict.
	if _, err := orders.ApplyWrite("ord-1", f2, 1, "SHIPPED"); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("replayed CAS version err = %v, want %v", err, ErrVersionConflict)
	}

	final, err := orders.GetOrder("ord-1")
	if err != nil {
		t.Fatalf("final GetOrder failed: %v", err)
	}
	if final.Status != "CAPTURED" || final.Version != 2 || final.CurrentFence != 2 {
		t.Fatalf("final OrderState = %+v, want Status=CAPTURED Version=2 CurrentFence=2", final)
	}
}
