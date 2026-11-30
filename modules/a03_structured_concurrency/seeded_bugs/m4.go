//go:build ignore

package a03concurrency

import (
	"context"
	"errors"
	"sync"
)

var (
	ErrNotImplemented     = errors.New("a03: not implemented")
	ErrInvalidConcurrency = errors.New("a03: maxConcurrency must be >= 1")
	ErrNoProviders        = errors.New("a03: at least one provider call is required")
)

type Task struct {
	ID      string
	Payload string
}

type Result struct {
	TaskID string
	Output string
}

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
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// Mutant m4: in RaceFirstSuccess, sends to an unbuffered channel without select
// on childCtx.Done() and returns without waiting for loser goroutines (leaking them).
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
	// BUG (m4): unbuffered channel + unconditional send + no wg.Wait() leaks loser goroutines.
	outcomes := make(chan callOutcome)

	for _, call := range calls {
		fn := call
		go func() {
			val, err := fn(childCtx)
			outcomes <- callOutcome{val: val, err: err}
		}()
	}

	var errs []error
	for completed := 0; completed < len(calls); {
		select {
		case <-ctx.Done():
			cancel()
			return "", ctx.Err()
		case res := <-outcomes:
			completed++
			if res.err == nil {
				cancel()
				return res.val, nil
			}
			errs = append(errs, res.err)
		}
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", errors.Join(errs...)
}
