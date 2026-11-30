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

func TestRuntime_SynctestDispatchBatchVirtualCancellation(t *testing.T) {
	wallStart := time.Now()

	synctest.Test(t, func(t *testing.T) {
		errFail := errors.New("inventory shard unavailable")
		tasks := []Task{
			{ID: "ord-fail", Payload: "x"},
			{ID: "ord-slow-1", Payload: "y"},
			{ID: "ord-slow-2", Payload: "z"},
			{ID: "ord-queued", Payload: "q"},
		}

		virtStart := time.Now()
		var (
			canceled atomic.Int32
			launched atomic.Int32
		)

		_, err := DispatchBatch(context.Background(), 3, tasks, func(ctx context.Context, task Task) (string, error) {
			launched.Add(1)
			if task.ID == "ord-fail" {
				time.Sleep(25 * time.Millisecond)
				return "", errFail
			}
			select {
			case <-ctx.Done():
				canceled.Add(1)
				return "", ctx.Err()
			case <-time.After(30 * time.Second):
				return "never", nil
			}
		})

		virtElapsed := time.Since(virtStart)
		if !errors.Is(err, errFail) {
			t.Fatalf("err = %v, want %v", err, errFail)
		}
		if virtElapsed != 25*time.Millisecond {
			t.Fatalf("virtual elapsed = %v, want 25ms (siblings must cancel immediately)", virtElapsed)
		}
		if canceled.Load() != 2 {
			t.Fatalf("canceled siblings = %d, want 2", canceled.Load())
		}
		if launched.Load() != 3 {
			t.Fatalf("launched = %d, want 3 (4th task must not start after cancellation)", launched.Load())
		}
	})

	wallElapsed := time.Since(wallStart)
	t.Logf("synctest DispatchBatch cancellation completed in %v wall time (simulated 30s slow siblings)", wallElapsed)
	if wallElapsed > 500*time.Millisecond {
		t.Fatalf("synctest took %v wall time, expected near-instant virtual clock execution", wallElapsed)
	}
}

func TestRuntime_SynctestRaceFirstSuccessFastWinnerCancelsSlowLosers(t *testing.T) {
	wallStart := time.Now()

	synctest.Test(t, func(t *testing.T) {
		virtStart := time.Now()
		var canceled atomic.Int32

		calls := []func(context.Context) (string, error){
			func(ctx context.Context) (string, error) {
				select {
				case <-time.After(10 * time.Millisecond):
					return "edge-ap-fast", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			},
			func(ctx context.Context) (string, error) {
				select {
				case <-time.After(10 * time.Second):
					return "us-slow", nil
				case <-ctx.Done():
					canceled.Add(1)
					return "", ctx.Err()
				}
			},
			func(ctx context.Context) (string, error) {
				select {
				case <-time.After(30 * time.Second):
					return "eu-very-slow", nil
				case <-ctx.Done():
					canceled.Add(1)
					return "", ctx.Err()
				}
			},
		}

		got, err := RaceFirstSuccess(context.Background(), calls)
		virtElapsed := time.Since(virtStart)

		if err != nil {
			t.Fatalf("RaceFirstSuccess failed: %v", err)
		}
		if got != "edge-ap-fast" {
			t.Fatalf("winner = %q, want %q", got, "edge-ap-fast")
		}
		if virtElapsed != 10*time.Millisecond {
			t.Fatalf("virtual elapsed = %v, want 10ms", virtElapsed)
		}
		if canceled.Load() != 2 {
			t.Fatalf("canceled losers = %d, want 2", canceled.Load())
		}
	})

	wallElapsed := time.Since(wallStart)
	t.Logf("synctest RaceFirstSuccess completed in %v wall time (simulated 10s/30s slow losers)", wallElapsed)
	if wallElapsed > 500*time.Millisecond {
		t.Fatalf("synctest took %v wall time, expected near-instant virtual clock execution", wallElapsed)
	}
}

func TestRuntime_ZeroGoroutineLeaksCoreAndAudit(t *testing.T) {
	prof := pprof.Lookup("goroutineleak")
	if prof == nil {
		t.Fatal("Go 1.27 runtime/pprof.Lookup(\"goroutineleak\") returned nil")
	}

	runtime.GC()
	baseline := runtime.NumGoroutine()

	const rounds = 20
	errBoom := errors.New("injected failure")

	// Exercise Drill A: DispatchBatch (error cancellation + parent cancel + success)
	for r := range rounds {
		tasks := make([]Task, 8)
		for i := range tasks {
			tasks[i] = Task{ID: fmt.Sprintf("r%d-t%d", r, i), Payload: "p"}
		}
		_, err := DispatchBatch(context.Background(), 3, tasks, func(ctx context.Context, task Task) (string, error) {
			if strings.HasSuffix(task.ID, "-t0") {
				return "", errBoom
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(500 * time.Millisecond):
				return "late", nil
			}
		})
		if !errors.Is(err, errBoom) {
			t.Fatalf("round %d DispatchBatch err = %v, want %v", r, err, errBoom)
		}
	}

	// Exercise Drill A: RaceFirstSuccess (fast winner canceling slow losers)
	for r := range rounds {
		got, err := RaceFirstSuccess(context.Background(), []func(context.Context) (string, error){
			func(_ context.Context) (string, error) {
				return fmt.Sprintf("win-%d", r), nil
			},
			func(ctx context.Context) (string, error) {
				<-ctx.Done()
				return "", ctx.Err()
			},
			func(ctx context.Context) (string, error) {
				<-ctx.Done()
				return "", ctx.Err()
			},
		})
		if err != nil || got != fmt.Sprintf("win-%d", r) {
			t.Fatalf("round %d RaceFirstSuccess = (%q, %v)", r, got, err)
		}
	}

	// Exercise Drill B: EnrichOrders (error cancellation + happy path)
	for r := range rounds {
		items := make([]EnrichmentItem, 8)
		for i := range items {
			items[i] = EnrichmentItem{OrderID: fmt.Sprintf("e%d-%d", r, i), Region: "us-west"}
		}

		// Happy path
		res, err := EnrichOrders(context.Background(), 3, items, func(_ context.Context, it EnrichmentItem) (string, error) {
			return it.Region + ":" + it.OrderID, nil
		})
		if err != nil || len(res) != len(items) {
			t.Fatalf("round %d EnrichOrders happy path failed: len=%d err=%v", r, len(res), err)
		}

		// Error cancellation path
		_, err = EnrichOrders(context.Background(), 3, items, func(ctx context.Context, it EnrichmentItem) (string, error) {
			if strings.HasSuffix(it.OrderID, "-0") {
				return "", errBoom
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(500 * time.Millisecond):
				return "late", nil
			}
		})
		if !errors.Is(err, errBoom) {
			t.Fatalf("round %d EnrichOrders error path err = %v, want %v", r, err, errBoom)
		}
	}

	// Trigger multiple GC cycles so Go 1.27's goroutineleak detector marks any
	// permanently unreachable blocked goroutines.
	runtime.Gosched()
	runtime.GC()
	runtime.GC()

	var buf bytes.Buffer
	if err := prof.WriteTo(&buf, 1); err != nil {
		t.Fatalf("pprof.Lookup(\"goroutineleak\").WriteTo failed: %v", err)
	}
	profileText := buf.String()
	if strings.Contains(profileText, "a03concurrency") || strings.Contains(profileText, "a03_structured_concurrency") {
		t.Fatalf("Go 1.27 goroutineleak profile detected leaked package goroutines:\n%s", profileText)
	}

	after := runtime.NumGoroutine()
	if after > baseline+4 {
		t.Fatalf("goroutine count grew unexpectedly: baseline=%d after=%d (delta=%d)\n%s",
			baseline, after, after-baseline, profileText)
	}
}
