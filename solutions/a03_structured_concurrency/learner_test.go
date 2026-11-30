package a03concurrency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestDispatchBatchEnforcesConcurrencyBound(t *testing.T) {
	const (
		limit     = 2
		taskCount = 10
	)
	tasks := make([]Task, taskCount)
	for i := range tasks {
		tasks[i] = Task{ID: fmt.Sprintf("ord-%02d", i), Payload: fmt.Sprintf("p-%02d", i)}
	}

	var active atomic.Int32
	var peak atomic.Int32

	synctest.Test(t, func(t *testing.T) {
		res, err := DispatchBatch(context.Background(), limit, tasks, func(_ context.Context, task Task) (string, error) {
			cur := active.Add(1)
			defer active.Add(-1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			return "ok:" + task.Payload, nil
		})
		if err != nil {
			t.Fatalf("DispatchBatch failed: %v", err)
		}
		if len(res) != taskCount {
			t.Fatalf("len(res) = %d, want %d", len(res), taskCount)
		}
	})

	if got := peak.Load(); got > limit {
		t.Fatalf("peak concurrency = %d, exceeded maxConcurrency = %d", got, limit)
	}
	if got := peak.Load(); got < limit {
		t.Fatalf("peak concurrency = %d, want %d (work did not saturate bounded pool)", got, limit)
	}
}

func TestDispatchBatchPreservesInputOrder(t *testing.T) {
	tasks := []Task{
		{ID: "ord-0", Payload: "slowest"},
		{ID: "ord-1", Payload: "slow"},
		{ID: "ord-2", Payload: "fast"},
		{ID: "ord-3", Payload: "fastest"},
	}
	delays := map[string]time.Duration{
		"ord-0": 40 * time.Millisecond,
		"ord-1": 30 * time.Millisecond,
		"ord-2": 20 * time.Millisecond,
		"ord-3": 5 * time.Millisecond,
	}

	synctest.Test(t, func(t *testing.T) {
		got, err := DispatchBatch(context.Background(), 4, tasks, func(_ context.Context, task Task) (string, error) {
			time.Sleep(delays[task.ID])
			return "fulfilled:" + task.Payload, nil
		})
		if err != nil {
			t.Fatalf("DispatchBatch failed: %v", err)
		}
		if len(got) != len(tasks) {
			t.Fatalf("len(got) = %d, want %d", len(got), len(tasks))
		}
		for i, task := range tasks {
			wantOut := "fulfilled:" + task.Payload
			if got[i].TaskID != task.ID || got[i].Output != wantOut {
				t.Fatalf("got[%d] = %+v, want {TaskID:%q Output:%q}", i, got[i], task.ID, wantOut)
			}
		}
	})
}

func TestDispatchBatchCancelsSiblingsOnFirstError(t *testing.T) {
	errBoom := errors.New("payment provider down")
	tasks := []Task{
		{ID: "ord-fail", Payload: "bad"},
		{ID: "ord-sibling-1", Payload: "hold"},
		{ID: "ord-sibling-2", Payload: "hold"},
	}

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var (
			siblingCanceled atomic.Int32
			inFlight        atomic.Int32
		)

		_, err := DispatchBatch(context.Background(), 3, tasks, func(ctx context.Context, task Task) (string, error) {
			inFlight.Add(1)
			defer inFlight.Add(-1)

			if task.ID == "ord-fail" {
				time.Sleep(5 * time.Millisecond)
				return "", errBoom
			}

			select {
			case <-ctx.Done():
				siblingCanceled.Add(1)
				return "", ctx.Err()
			case <-time.After(5 * time.Second):
				return "too-late", nil
			}
		})

		if !errors.Is(err, errBoom) {
			t.Fatalf("err = %v, want %v", err, errBoom)
		}
		if stillRunning := inFlight.Load(); stillRunning != 0 {
			t.Fatalf("DispatchBatch returned with %d workers still running", stillRunning)
		}
		if got := siblingCanceled.Load(); got != 2 {
			t.Fatalf("siblingCanceled = %d, want 2", got)
		}
		if elapsed := time.Since(start); elapsed >= time.Second {
			t.Fatalf("virtual elapsed = %v, expected immediate sibling cancellation", elapsed)
		}
	})
}

func TestRaceFirstSuccessCancelsAndReapsLosersWithoutLeak(t *testing.T) {
	const losers = 3
	var (
		loserCanceled atomic.Int32
		loserExited   atomic.Int32
		inFlight      atomic.Int32
	)
	ready := make(chan struct{}, losers)

	calls := make([]func(context.Context) (string, error), 0, losers+1)
	calls = append(calls, func(ctx context.Context) (string, error) {
		inFlight.Add(1)
		defer inFlight.Add(-1)
		// Ensure all slow providers are actively executing before winning.
		for range losers {
			select {
			case <-ready:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "primary-win", nil
	})
	for range losers {
		calls = append(calls, func(ctx context.Context) (string, error) {
			inFlight.Add(1)
			defer func() {
				inFlight.Add(-1)
				loserExited.Add(1)
			}()
			ready <- struct{}{}
			select {
			case <-ctx.Done():
				loserCanceled.Add(1)
				return "", ctx.Err()
			case <-time.After(3 * time.Second):
				return "slow-win", nil
			}
		})
	}

	got, err := RaceFirstSuccess(context.Background(), calls)
	if err != nil {
		t.Fatalf("RaceFirstSuccess failed: %v", err)
	}
	if got != "primary-win" {
		t.Fatalf("winner = %q, want %q", got, "primary-win")
	}
	if running := inFlight.Load(); running != 0 {
		t.Fatalf("RaceFirstSuccess returned while %d goroutine(s) still running", running)
	}
	if exited := loserExited.Load(); exited != losers {
		t.Fatalf("loserExited = %d, want %d", exited, losers)
	}
	if canceled := loserCanceled.Load(); canceled != losers {
		t.Fatalf("loserCanceled = %d, want %d", canceled, losers)
	}

	time.Sleep(5 * time.Millisecond)
	runtime.GC()
	runtime.GC()
	prof := pprof.Lookup("goroutineleak")
	if prof == nil {
		t.Fatal("Go 1.27 goroutineleak profile not available")
	}
	var buf bytes.Buffer
	if err := prof.WriteTo(&buf, 1); err != nil {
		t.Fatalf("WriteTo(goroutineleak) failed: %v", err)
	}
	if strings.Contains(buf.String(), "RaceFirstSuccess") {
		t.Fatalf("leaked goroutine detected in RaceFirstSuccess:\n%s", buf.String())
	}
}

func TestRaceFirstSuccessValidationAndAllErrors(t *testing.T) {
	if _, err := RaceFirstSuccess(context.Background(), nil); !errors.Is(err, ErrNoProviders) {
		t.Fatalf("empty providers err = %v, want %v", err, ErrNoProviders)
	}

	errPrimary := errors.New("primary 503")
	errBackup := errors.New("backup timeout")

	_, err := RaceFirstSuccess(context.Background(), []func(context.Context) (string, error){
		func(_ context.Context) (string, error) { return "", errPrimary },
		func(_ context.Context) (string, error) { return "", errBackup },
	})
	if err == nil {
		t.Fatal("expected error when all providers fail, got nil")
	}
	if !errors.Is(err, errPrimary) && !errors.Is(err, errBackup) {
		t.Fatalf("error = %v, expected to match at least one provider failure", err)
	}
}
