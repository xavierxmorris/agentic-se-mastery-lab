package a03concurrency

import (
	"context"
	"errors"
	"sync"
)

// EnrichmentItem identifies an OrderPulse order awaiting regional metadata lookup.
type EnrichmentItem struct {
	OrderID string
	Region  string
}

// EnrichOrders enriches each order concurrently using at most workers concurrent
// lookups, canceling siblings on first error, avoiding map data races, and waiting
// for all spawned goroutines to exit before returning.
func EnrichOrders(
	ctx context.Context,
	workers int,
	items []EnrichmentItem,
	lookup func(context.Context, EnrichmentItem) (string, error),
) (map[string]string, error) {
	if workers < 1 {
		return nil, ErrInvalidConcurrency
	}
	if len(items) == 0 {
		return map[string]string{}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Pre-allocated slot per index eliminates concurrent map mutation entirely;
	// the output map is constructed sequentially only after wg.Wait() completes.
	values := make([]string, len(items))
	sem := make(chan struct{}, workers)

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)

	recordErr := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	for i, item := range items {
		if childCtx.Err() != nil {
			break
		}
		select {
		case <-childCtx.Done():
			// Stop dispatching remaining items after cancellation.
		case sem <- struct{}{}:
			if childCtx.Err() != nil {
				<-sem
				break
			}
			idx, current := i, item
			wg.Go(func() {
				defer func() { <-sem }()
				val, err := lookup(childCtx, current)
				if err != nil {
					recordErr(err)
					return
				}
				values[idx] = val
			})
			continue
		}
		break
	}

	wg.Wait()

	if firstErr != nil {
		if ctx.Err() != nil && errors.Is(firstErr, context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	results := make(map[string]string, len(items))
	for i, item := range items {
		results[item.OrderID] = values[i]
	}
	return results, nil
}
