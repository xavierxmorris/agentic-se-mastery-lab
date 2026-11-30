package a03concurrency

import (
	"context"
	"errors"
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
//
// Contract:
//   - Returns ErrInvalidConcurrency if maxConcurrency < 1.
//   - Returns []Result{}, nil for an empty tasks slice.
//   - Derives a cancellable child context; on the first task error, cancels the
//     child context immediately, stops launching new tasks, waits for all started
//     goroutines to exit cleanly, and returns the first error.
//   - If ctx is already canceled or cancels mid-dispatch, stops launching new
//     tasks, waits for in-flight workers, and returns ctx.Err().
func DispatchBatch(
	ctx context.Context,
	maxConcurrency int,
	tasks []Task,
	fn func(context.Context, Task) (string, error),
) ([]Result, error) {
	if maxConcurrency < 1 {
		return nil, ErrInvalidConcurrency
	}
	_, _, _ = ctx, tasks, fn
	return nil, ErrNotImplemented
}

// RaceFirstSuccess launches all provider calls concurrently under a derived
// cancellable context and returns the first non-error result.
//
// Contract:
//   - Returns ErrNoProviders if len(calls) == 0.
//   - Cancels losing providers as soon as a winner succeeds and waits for ALL
//     spawned goroutines to exit cleanly before returning (zero goroutine leaks).
//   - If all providers fail, returns their joined errors (or last error).
//   - If ctx cancels before any provider succeeds, cancels losers, waits for
//     cleanup, and returns ctx.Err().
func RaceFirstSuccess(
	ctx context.Context,
	calls []func(context.Context) (string, error),
) (string, error) {
	if len(calls) == 0 {
		return "", ErrNoProviders
	}
	_, _ = ctx, calls
	return "", ErrNotImplemented
}
