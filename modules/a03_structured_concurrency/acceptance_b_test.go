package a03concurrency

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcceptanceB_EnrichOrdersValidationAndEmpty(t *testing.T) {
	for _, bad := range []int{0, -3} {
		_, err := EnrichOrders(context.Background(), bad, []EnrichmentItem{{OrderID: "o1", Region: "us-east"}}, func(_ context.Context, _ EnrichmentItem) (string, error) {
			t.Fatal("lookup must not run when workers < 1")
			return "", nil
		})
		if !errors.Is(err, ErrInvalidConcurrency) {
			t.Fatalf("workers=%d: err = %v, want %v", bad, err, ErrInvalidConcurrency)
		}
	}

	got, err := EnrichOrders(context.Background(), 2, nil, func(_ context.Context, _ EnrichmentItem) (string, error) {
		t.Fatal("lookup must not run on empty items")
		return "", nil
	})
	if err != nil {
		t.Fatalf("empty items returned error: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("empty items returned %#v, want non-nil empty map", got)
	}
}

func TestAcceptanceB_EnrichOrdersBoundedWorkersAndCompleteMap(t *testing.T) {
	const (
		workers = 3
		count   = 24
	)
	items := make([]EnrichmentItem, count)
	for i := range items {
		items[i] = EnrichmentItem{
			OrderID: fmt.Sprintf("ord-%03d", i),
			Region:  fmt.Sprintf("reg-%d", i%4),
		}
	}

	var (
		active atomic.Int32
		peak   atomic.Int32
	)

	got, err := EnrichOrders(context.Background(), workers, items, func(_ context.Context, item EnrichmentItem) (string, error) {
		cur := active.Add(1)
		defer active.Add(-1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(8 * time.Millisecond)
		return item.Region + ":" + item.OrderID, nil
	})
	if err != nil {
		t.Fatalf("EnrichOrders failed: %v", err)
	}
	if p := peak.Load(); p > workers {
		t.Fatalf("peak active lookups = %d, exceeded workers cap = %d", p, workers)
	}
	if p := peak.Load(); p < 2 {
		t.Fatalf("peak active lookups = %d, expected concurrent execution (>= 2)", p)
	}
	if len(got) != count {
		t.Fatalf("len(results) = %d, want %d", len(got), count)
	}
	for _, item := range items {
		want := item.Region + ":" + item.OrderID
		if got[item.OrderID] != want {
			t.Fatalf("results[%q] = %q, want %q", item.OrderID, got[item.OrderID], want)
		}
	}
}

func TestAcceptanceB_EnrichOrdersCancelsSiblingsAndWaitsOnError(t *testing.T) {
	errLookup := errors.New("region directory 503")
	items := make([]EnrichmentItem, 10)
	for i := range items {
		items[i] = EnrichmentItem{
			OrderID: fmt.Sprintf("ord-%02d", i),
			Region:  "ap-southeast-2",
		}
	}

	parentCtx, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()

	var (
		inFlight        atomic.Int32
		siblingCanceled atomic.Int32
	)
	siblingsReady := make(chan struct{}, 2)

	_, err := EnrichOrders(parentCtx, 3, items, func(ctx context.Context, item EnrichmentItem) (string, error) {
		inFlight.Add(1)
		defer inFlight.Add(-1)

		if item.OrderID == "ord-00" {
			for range 2 {
				select {
				case <-siblingsReady:
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			return "", errLookup
		}

		select {
		case siblingsReady <- struct{}{}:
		default:
		}

		select {
		case <-ctx.Done():
			siblingCanceled.Add(1)
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
			return "stale", nil
		}
	})

	if !errors.Is(err, errLookup) {
		t.Fatalf("err = %v, want %v", err, errLookup)
	}
	if running := inFlight.Load(); running != 0 {
		t.Fatalf("EnrichOrders returned while %d lookup goroutine(s) were still active", running)
	}
	if c := siblingCanceled.Load(); c < 2 {
		t.Fatalf("siblingCanceled = %d, want >= 2 (sibling lookups were not canceled on error)", c)
	}
}

func TestAcceptanceB_EnrichOrdersParentContextCancel(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	var calls atomic.Int32
	_, err := EnrichOrders(canceledCtx, 2, []EnrichmentItem{{OrderID: "o1", Region: "eu-west"}}, func(_ context.Context, _ EnrichmentItem) (string, error) {
		calls.Add(1)
		return "ok", nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled ctx err = %v, want %v", err, context.Canceled)
	}
	if calls.Load() != 0 {
		t.Fatalf("pre-canceled ctx launched %d lookup(s), want 0", calls.Load())
	}
}
