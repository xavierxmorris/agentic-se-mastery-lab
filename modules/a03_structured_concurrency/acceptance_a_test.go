package a03concurrency

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcceptanceA_DispatchBatchValidationAndEmpty(t *testing.T) {
	for _, bad := range []int{0, -1, -100} {
		_, err := DispatchBatch(context.Background(), bad, []Task{{ID: "1"}}, func(_ context.Context, _ Task) (string, error) {
			t.Fatal("fn must not be called when maxConcurrency is invalid")
			return "", nil
		})
		if !errors.Is(err, ErrInvalidConcurrency) {
			t.Fatalf("maxConcurrency=%d: err = %v, want %v", bad, err, ErrInvalidConcurrency)
		}
	}

	called := false
	for _, empty := range [][]Task{nil, {}} {
		got, err := DispatchBatch(context.Background(), 4, empty, func(_ context.Context, _ Task) (string, error) {
			called = true
			return "", nil
		})
		if err != nil {
			t.Fatalf("empty tasks returned unexpected error: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("empty tasks returned %#v, want non-nil empty []Result{}", got)
		}
	}
	if called {
		t.Fatal("fn was called for empty task slice")
	}
}

func TestAcceptanceA_DispatchBatchOrderAndBoundedConcurrency(t *testing.T) {
	const (
		maxConc   = 3
		taskCount = 18
	)
	tasks := make([]Task, taskCount)
	for i := range tasks {
		tasks[i] = Task{
			ID:      fmt.Sprintf("order-%02d", i),
			Payload: fmt.Sprintf("sku-%02d", i),
		}
	}

	var (
		active atomic.Int32
		peak   atomic.Int32
	)

	got, err := DispatchBatch(context.Background(), maxConc, tasks, func(_ context.Context, task Task) (string, error) {
		cur := active.Add(1)
		defer active.Add(-1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}

		// Reverse-staggered durations force later tasks to finish ahead of earlier ones.
		switch task.ID {
		case "order-00", "order-01":
			time.Sleep(35 * time.Millisecond)
		case "order-02", "order-03":
			time.Sleep(20 * time.Millisecond)
		default:
			time.Sleep(5 * time.Millisecond)
		}
		return "shipped:" + task.Payload, nil
	})
	if err != nil {
		t.Fatalf("DispatchBatch failed: %v", err)
	}
	if len(got) != taskCount {
		t.Fatalf("len(got) = %d, want %d", len(got), taskCount)
	}
	if p := peak.Load(); p > maxConc {
		t.Fatalf("peak concurrency = %d, exceeded maxConcurrency = %d", p, maxConc)
	}
	if p := peak.Load(); p < 2 {
		t.Fatalf("peak concurrency = %d, expected concurrent execution (>= 2)", p)
	}

	for i, task := range tasks {
		wantOut := "shipped:" + task.Payload
		if got[i].TaskID != task.ID || got[i].Output != wantOut {
			t.Fatalf("result[%d] = %+v, want {TaskID:%q Output:%q}", i, got[i], task.ID, wantOut)
		}
	}
}

func TestAcceptanceA_DispatchBatchFailFastCancelsSiblingsAndWaits(t *testing.T) {
	errWarehouse := errors.New("warehouse inventory lock failed")
	tasks := make([]Task, 12)
	for i := range tasks {
		tasks[i] = Task{ID: fmt.Sprintf("ord-%02d", i), Payload: "item"}
	}

	var (
		started         atomic.Int32
		inFlight        atomic.Int32
		siblingCanceled atomic.Int32
	)
	siblingsReady := make(chan struct{}, 2)

	_, err := DispatchBatch(context.Background(), 3, tasks, func(ctx context.Context, task Task) (string, error) {
		started.Add(1)
		inFlight.Add(1)
		defer inFlight.Add(-1)

		if task.ID == "ord-00" {
			// Wait until both sibling slots are occupied before failing.
			for range 2 {
				select {
				case <-siblingsReady:
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			return "", errWarehouse
		}

		select {
		case siblingsReady <- struct{}{}:
		default:
		}

		select {
		case <-ctx.Done():
			siblingCanceled.Add(1)
			return "", ctx.Err()
		case <-time.After(3 * time.Second):
			return "unexpected-finish", nil
		}
	})

	if !errors.Is(err, errWarehouse) {
		t.Fatalf("err = %v, want %v", err, errWarehouse)
	}
	if running := inFlight.Load(); running != 0 {
		t.Fatalf("DispatchBatch returned while %d workers were still running", running)
	}
	if c := siblingCanceled.Load(); c < 2 {
		t.Fatalf("siblingCanceled = %d, want >= 2", c)
	}
	if s := started.Load(); s >= int32(len(tasks)) {
		t.Fatalf("started = %d of %d tasks; dispatcher failed to stop launching queued tasks after error", s, len(tasks))
	}
}

func TestAcceptanceA_DispatchBatchContextCancellation(t *testing.T) {
	// Pre-canceled context must launch zero workers and return context.Canceled.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()

	var preCalls atomic.Int32
	_, err := DispatchBatch(preCtx, 4, []Task{{ID: "1"}, {ID: "2"}}, func(_ context.Context, _ Task) (string, error) {
		preCalls.Add(1)
		return "ok", nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled ctx err = %v, want %v", err, context.Canceled)
	}
	if preCalls.Load() != 0 {
		t.Fatalf("pre-canceled ctx invoked fn %d time(s), want 0", preCalls.Load())
	}

	// Mid-dispatch cancellation must halt remaining work and join active workers.
	midCtx, midCancel := context.WithCancel(context.Background())
	defer midCancel()

	tasks := make([]Task, 10)
	for i := range tasks {
		tasks[i] = Task{ID: fmt.Sprintf("mid-%02d", i)}
	}

	var (
		launched atomic.Int32
		inFlight atomic.Int32
	)
	firstEntered := make(chan struct{}, 2)

	go func() {
		<-firstEntered
		midCancel()
	}()

	_, err = DispatchBatch(midCtx, 2, tasks, func(ctx context.Context, _ Task) (string, error) {
		launched.Add(1)
		inFlight.Add(1)
		defer inFlight.Add(-1)

		select {
		case firstEntered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return "", ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-cancel err = %v, want %v", err, context.Canceled)
	}
	if inFlight.Load() != 0 {
		t.Fatalf("inFlight = %d after return, want 0", inFlight.Load())
	}
	if launched.Load() >= int32(len(tasks)) {
		t.Fatalf("launched = %d of %d tasks; expected early stop on parent cancel", launched.Load(), len(tasks))
	}
}

func TestAcceptanceA_RaceFirstSuccessFastWinnerAndCancelLosers(t *testing.T) {
	if _, err := RaceFirstSuccess(context.Background(), nil); !errors.Is(err, ErrNoProviders) {
		t.Fatalf("empty providers err = %v, want %v", err, ErrNoProviders)
	}

	var (
		inFlight      atomic.Int32
		loserCanceled atomic.Int32
	)
	loserReady := make(chan struct{}, 1)

	calls := []func(context.Context) (string, error){
		// Provider 0 fails immediately — must NOT cancel the race.
		func(_ context.Context) (string, error) {
			inFlight.Add(1)
			defer inFlight.Add(-1)
			return "", errors.New("provider-0 502 bad gateway")
		},
		// Provider 1 wins once loser is running.
		func(ctx context.Context) (string, error) {
			inFlight.Add(1)
			defer inFlight.Add(-1)
			select {
			case <-loserReady:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			return "provider-1-quote", nil
		},
		// Provider 2 is slow and must be canceled and waited on before return.
		func(ctx context.Context) (string, error) {
			inFlight.Add(1)
			defer inFlight.Add(-1)
			loserReady <- struct{}{}
			select {
			case <-ctx.Done():
				loserCanceled.Add(1)
				return "", ctx.Err()
			case <-time.After(3 * time.Second):
				return "provider-2-slow", nil
			}
		},
	}

	got, err := RaceFirstSuccess(context.Background(), calls)
	if err != nil {
		t.Fatalf("RaceFirstSuccess failed: %v", err)
	}
	if got != "provider-1-quote" {
		t.Fatalf("winner = %q, want %q", got, "provider-1-quote")
	}
	if inFlight.Load() != 0 {
		t.Fatalf("RaceFirstSuccess returned while %d provider(s) still running", inFlight.Load())
	}
	if loserCanceled.Load() != 1 {
		t.Fatalf("loserCanceled = %d, want 1", loserCanceled.Load())
	}
}

func TestAcceptanceA_RaceFirstSuccessAllFailAndParentCancel(t *testing.T) {
	errA := errors.New("carrier-A unavailable")
	errB := errors.New("carrier-B rate limited")

	_, err := RaceFirstSuccess(context.Background(), []func(context.Context) (string, error){
		func(_ context.Context) (string, error) { return "", errA },
		func(_ context.Context) (string, error) { return "", errB },
	})
	if err == nil {
		t.Fatal("expected non-nil error when all providers fail")
	}
	if !errors.Is(err, errA) && !errors.Is(err, errB) {
		t.Fatalf("all-fail err = %v, expected to wrap provider failures", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	var inFlight atomic.Int32
	_, err = RaceFirstSuccess(ctx, []func(context.Context) (string, error){
		func(c context.Context) (string, error) {
			inFlight.Add(1)
			defer inFlight.Add(-1)
			<-c.Done()
			return "", c.Err()
		},
		func(c context.Context) (string, error) {
			inFlight.Add(1)
			defer inFlight.Add(-1)
			<-c.Done()
			return "", c.Err()
		},
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("parent timeout err = %v, want %v", err, context.DeadlineExceeded)
	}
	if inFlight.Load() != 0 {
		t.Fatalf("inFlight = %d after timeout return, want 0", inFlight.Load())
	}
}
