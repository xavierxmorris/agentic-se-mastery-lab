package a06resilience

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"testing/synctest"
	"time"
)

func TestExecuteWithRetryStopsImmediatelyOnNonRetryableError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rng := rand.New(rand.NewPCG(10, 20))
		permErr := errors.New("400 invalid schema")
		attempts := 0

		err := ExecuteWithRetry(
			t.Context(),
			RetryConfig{MaxAttempts: 5, BaseDelay: time.Second, MaxDelay: 10 * time.Second},
			rng,
			func(e error) bool { return !errors.Is(e, permErr) },
			func(context.Context) error {
				attempts++
				return permErr
			},
		)
		if !errors.Is(err, permErr) {
			t.Fatalf("expected permErr, got %v", err)
		}
		// Must not retry non-retryable errors (kills m1).
		if attempts != 1 {
			t.Fatalf("non-retryable error was retried: attempts=%d, want 1", attempts)
		}
	})
}

func TestFullJitterDelayGrowsExponentiallyWithVarianceAndCap(t *testing.T) {
	rng := rand.New(rand.NewPCG(101, 202))
	base := 50 * time.Millisecond
	maxDelay := 500 * time.Millisecond

	// Must have jitter variance on attempt 1 (kills fixed-base m2).
	distinct := make(map[time.Duration]struct{})
	for range 32 {
		d := FullJitterDelay(1, base, maxDelay, rng)
		if d < 0 || d > base {
			t.Fatalf("attempt 1 delay %v outside [0, %v]", d, base)
		}
		distinct[d] = struct{}{}
	}
	if len(distinct) < 5 {
		t.Fatalf("FullJitterDelay returned fixed/near-fixed delay (%d distinct values)", len(distinct))
	}

	// Higher attempts must grow beyond base while staying <= maxDelay.
	exceededBase := false
	for range 48 {
		d := FullJitterDelay(5, base, maxDelay, rng)
		if d < 0 || d > maxDelay {
			t.Fatalf("attempt 5 delay %v exceeded cap %v", d, maxDelay)
		}
		if d > base {
			exceededBase = true
		}
	}
	if !exceededBase {
		t.Fatalf("FullJitterDelay never exceeded base=%v on attempt 5", base)
	}
}

func TestCircuitBreakerRecoversAfterCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cb, err := NewCircuitBreaker(2, 15*time.Second)
		if err != nil {
			t.Fatalf("NewCircuitBreaker: %v", err)
		}
		down := errors.New("503 service unavailable")

		_ = cb.Execute(func() error { return down })
		_ = cb.Execute(func() error { return down })
		if cb.State() != StateOpen {
			t.Fatalf("expected StateOpen, got %v", cb.State())
		}

		// Still open before cooldown expires.
		time.Sleep(14 * time.Second)
		if err := cb.Execute(func() error { return nil }); !errors.Is(err, ErrCircuitOpen) {
			t.Fatalf("expected ErrCircuitOpen before cooldown, got %v", err)
		}

		// After cooldown expires, breaker must transition Open -> HalfOpen -> Closed (kills m3).
		time.Sleep(1 * time.Second)
		if cb.State() != StateHalfOpen {
			t.Fatalf("expected StateHalfOpen after cooldown, got %v", cb.State())
		}
		if err := cb.Execute(func() error { return nil }); err != nil {
			t.Fatalf("half-open probe should execute and succeed, got %v", err)
		}
		if cb.State() != StateClosed {
			t.Fatalf("expected StateClosed after successful probe, got %v", cb.State())
		}
	})
}

func TestBoundedQueueEnforcesCapacityAndDeadLettersFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, err := NewBoundedQueue(2)
		if err != nil {
			t.Fatalf("NewBoundedQueue: %v", err)
		}

		if err := q.Enqueue(Job{ID: "job-1", Payload: "a"}); err != nil {
			t.Fatalf("enqueue job-1: %v", err)
		}
		if err := q.Enqueue(Job{ID: "job-2", Payload: "b"}); err != nil {
			t.Fatalf("enqueue job-2: %v", err)
		}
		// Capacity backpressure must reject 3rd job with ErrQueueFull (kills m4).
		if err := q.Enqueue(Job{ID: "job-3", Payload: "c"}); !errors.Is(err, ErrQueueFull) {
			t.Fatalf("expected ErrQueueFull when exceeding capacity=2, got %v", err)
		}
		if q.Len() != 2 {
			t.Fatalf("expected Len()==2, got %d", q.Len())
		}

		// Permanent failure moves job to DLQ with accurate attempt count.
		rng := rand.New(rand.NewPCG(7, 11))
		cfg := RetryConfig{MaxAttempts: 2, BaseDelay: 20 * time.Millisecond, MaxDelay: 100 * time.Millisecond}
		failErr := errors.New("permanent delivery error")

		processed, err := q.ProcessNext(t.Context(), cfg, rng, func(error) bool { return true }, func(context.Context, Job) error {
			return failErr
		})
		if !processed || !errors.Is(err, failErr) {
			t.Fatalf("expected (true, failErr), got (%v, %v)", processed, err)
		}
		dlq := q.DLQ()
		if len(dlq) != 1 || dlq[0].Job.ID != "job-1" || dlq[0].Attempts != 2 {
			t.Fatalf("unexpected DLQ entry: %+v", dlq)
		}
	})
}
