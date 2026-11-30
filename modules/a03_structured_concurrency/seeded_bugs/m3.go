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

// Mutant m3: fails to cancel sibling goroutines when a task returns an error.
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
			// BUG (m3): does not cancel a derived child context for sibling tasks.
		})
	}

	for i, task := range tasks {
		if ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case sem <- struct{}{}:
			if ctx.Err() != nil {
				<-sem
				break
			}
			idx, current := i, task
			wg.Go(func() {
				defer func() { <-sem }()
				out, err := fn(ctx, current)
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
