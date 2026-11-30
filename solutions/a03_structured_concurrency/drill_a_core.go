package a03concurrency

import (
	"context"
	"errors"
	"sync"
)

var (
	// ErrNotImplemented is returned by unimplemented starter stubs.
	ErrNotImplemented = errors.New("a03: not implemented")
	// ErrInvalidConcurrency indicates a non-positive concurrency limit.
	ErrInvalidConcurrency = errors.New("a03: maxConcurrency must be >= 1")
	// ErrNoProviders indicates RaceFirstSuccess was called with zero provider calls.
	ErrNoProviders = errors.New("a03: at least one provider call is required")
)

// Task represents a single OrderPulse fulfillment unit of work.
type Task struct {
	ID      string
	Payload string
}

// Result correlates a fulfillment worker output back to its originating Task.
type Result struct {
	TaskID string
	Output string
}

// DispatchBatch executes fn for each task with bounded concurrency (<= maxConcurrency)
// using sync.WaitGroup.Go, preserving exact input order in the returned slice.
func DispatchBatch(
	ctx context.Context,
	maxConcurrency int,
	tasks []Task,
	fn func(context.Context, Task) (string, error),
) ([]Result, error) {
	if maxConcurrency < 1 {
		return nil, ErrInvalidConcurrency
	}
	if len(tasks) == 0 {
		return []Result{}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make([]Result, len(tasks))
	sem := make(chan struct{}, maxConcurrency)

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

	for i, task := range tasks {
		if childCtx.Err() != nil {
			break
		}
		select {
		case <-childCtx.Done():
			// Stop dispatching new work immediately on cancellation.
		case sem <- struct{}{}:
			if childCtx.Err() != nil {
				<-sem
				break
			}
			idx, current := i, task
			wg.Go(func() {
				defer func() { <-sem }()
				out, err := fn(childCtx, current)
				if err != nil {
					recordErr(err)
					return
				}
				results[idx] = Result{
					TaskID: current.ID,
					Output: out,
				}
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
	return results, nil
}

// RaceFirstSuccess launches all provider calls concurrently under a derived
// cancellable context and returns the first non-error result after canceling
// and waiting for all spawned goroutines to exit cleanly.
func RaceFirstSuccess(
	ctx context.Context,
	calls []func(context.Context) (string, error),
) (string, error) {
	if len(calls) == 0 {
		return "", ErrNoProviders
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type callOutcome struct {
		val string
		err error
	}
	outcomes := make(chan callOutcome, len(calls))

	var wg sync.WaitGroup
	for _, call := range calls {
		fn := call
		wg.Go(func() {
			val, err := fn(childCtx)
			select {
			case outcomes <- callOutcome{val: val, err: err}:
			case <-childCtx.Done():
			}
		})
	}

	var errs []error
	for completed := 0; completed < len(calls); {
		select {
		case <-ctx.Done():
			cancel()
			wg.Wait()
			return "", ctx.Err()
		case res := <-outcomes:
			completed++
			if res.err == nil {
				cancel()
				wg.Wait()
				return res.val, nil
			}
			errs = append(errs, res.err)
		}
	}

	wg.Wait()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", errors.Join(errs...)
}
