package a06resilience

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"testing/synctest"
	"time"
)

func TestAcceptanceA_FullJitterDelayBoundsGrowthAndOverflowSafety(t *testing.T) {
	rng := rand.New(rand.NewPCG(11, 22))
	base := 100 * time.Millisecond
	maxDelay := 1 * time.Second

	// Sample attempt 1: values must lie in [0, base] and vary (not constant).
	seen := make(map[time.Duration]struct{})
	for range 64 {
		d := FullJitterDelay(1, base, maxDelay, rng)
		if d < 0 || d > base {
			t.Fatalf("attempt 1 delay out of [0, %v]: got %v", base, d)
		}
		seen[d] = struct{}{}
	}
	if len(seen) < 8 {
		t.Fatalf("FullJitterDelay lacks jitter variance: only %d distinct values in 64 samples", len(seen))
	}

	// Higher attempt (attempt 4 -> cap 800ms) must exceed base at least once across samples.
	sawAboveBase := false
	for range 64 {
		d := FullJitterDelay(4, base, maxDelay, rng)
		if d < 0 || d > 800*time.Millisecond {
			t.Fatalf("attempt 4 delay out of [0, 800ms]: got %v", d)
		}
		if d > base {
			sawAboveBase = true
		}
	}
	if !sawAboveBase {
		t.Fatalf("FullJitterDelay showed no exponential growth above base=%v on attempt 4", base)
	}

	// Extreme attempt count must never overflow int64 or exceed maxDelay.
	for _, attempt := range []int{20, 40, 62, 100} {
		for range 16 {
			d := FullJitterDelay(attempt, 5*time.Second, 30*time.Second, rng)
			if d < 0 || d > 30*time.Second {
				t.Fatalf("attempt %d overflow/cap violation: got %v", attempt, d)
			}
		}
	}
}

func TestAcceptanceA_ExecuteWithRetryPolicyBudgetAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rng := rand.New(rand.NewPCG(7, 13))

		// 1. Invalid config returns ErrInvalidConfig.
		err := ExecuteWithRetry(t.Context(), RetryConfig{MaxAttempts: 0, BaseDelay: time.Millisecond, MaxDelay: time.Second}, rng, nil, func(context.Context) error {
			return nil
		})
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for MaxAttempts=0, got %v", err)
		}

		// 2. Non-retryable error returns immediately on attempt 1 without sleeping.
		permErr := errors.New("permanent validation failure")
		calls := 0
		start := time.Now()
		err = ExecuteWithRetry(
			t.Context(),
			RetryConfig{MaxAttempts: 5, BaseDelay: 5 * time.Second, MaxDelay: 30 * time.Second},
			rng,
			func(e error) bool { return !errors.Is(e, permErr) },
			func(context.Context) error {
				calls++
				return permErr
			},
		)
		if !errors.Is(err, permErr) || calls != 1 || time.Since(start) != 0 {
			t.Fatalf("non-retryable error expected (permErr, calls=1, elapsed=0); got (%v, %d, %v)", err, calls, time.Since(start))
		}

		// 3. Transient errors retry until success.
		transient := errors.New("transient 503")
		calls = 0
		err = ExecuteWithRetry(
			t.Context(),
			RetryConfig{MaxAttempts: 4, BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second},
			rng,
			func(e error) bool { return errors.Is(e, transient) },
			func(context.Context) error {
				calls++
				if calls < 3 {
					return transient
				}
				return nil
			},
		)
		if err != nil || calls != 3 {
			t.Fatalf("expected success on attempt 3, got err=%v calls=%d", err, calls)
		}

		// 4. Shared RetryBudget caps total retries and returns ErrBudgetExhausted.
		budget := NewRetryBudget(1)
		calls = 0
		err = ExecuteWithRetry(
			t.Context(),
			RetryConfig{MaxAttempts: 5, BaseDelay: 50 * time.Millisecond, MaxDelay: time.Second, Budget: budget},
			rng,
			func(error) bool { return true },
			func(context.Context) error {
				calls++
				return transient
			},
		)
		if !errors.Is(err, ErrBudgetExhausted) || calls != 2 || budget.Remaining() != 0 {
			t.Fatalf("budget expected (ErrBudgetExhausted, calls=2, rem=0), got (%v, %d, %d)", err, calls, budget.Remaining())
		}
	})
}

func TestAcceptanceA_CircuitBreakerLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if _, err := NewCircuitBreaker(0, time.Second); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for threshold=0, got %v", err)
		}

		cb, err := NewCircuitBreaker(3, 10*time.Second)
		if err != nil {
			t.Fatalf("NewCircuitBreaker: %v", err)
		}
		if cb.State() != StateClosed {
			t.Fatalf("initial state expected StateClosed, got %v", cb.State())
		}

		boom := errors.New("downstream 503")
		// 2 failures + 1 success must reset consecutive failure counter.
		_ = cb.Execute(func() error { return boom })
		_ = cb.Execute(func() error { return boom })
		if cb.State() != StateClosed {
			t.Fatalf("should stay closed after 2/3 failures")
		}
		if err := cb.Execute(func() error { return nil }); err != nil {
			t.Fatalf("success call failed: %v", err)
		}

		// Now 3 consecutive failures trip to StateOpen.
		for range 3 {
			_ = cb.Execute(func() error { return boom })
		}
		if cb.State() != StateOpen {
			t.Fatalf("expected StateOpen after 3 consecutive failures, got %v", cb.State())
		}

		// Calls while Open fail fast without invoking fn.
		invoked := false
		err = cb.Execute(func() error {
			invoked = true
			return nil
		})
		if !errors.Is(err, ErrCircuitOpen) || invoked {
			t.Fatalf("expected fast ErrCircuitOpen without invoking fn, got err=%v invoked=%v", err, invoked)
		}

		// Wait out cooldown: transitions to Half-Open. A failing probe re-opens the circuit.
		time.Sleep(10 * time.Second)
		if cb.State() != StateHalfOpen {
			t.Fatalf("expected StateHalfOpen after cooldown, got %v", cb.State())
		}
		err = cb.Execute(func() error { return boom })
		if !errors.Is(err, boom) || cb.State() != StateOpen {
			t.Fatalf("failed probe should re-open circuit: err=%v state=%v", err, cb.State())
		}

		// Wait another cooldown: succeeding probe closes circuit.
		time.Sleep(10 * time.Second)
		err = cb.Execute(func() error { return nil })
		if err != nil || cb.State() != StateClosed {
			t.Fatalf("successful probe should close circuit: err=%v state=%v", err, cb.State())
		}
	})
}

func TestAcceptanceA_BoundedQueueBackpressureAndDLQ(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if _, err := NewBoundedQueue(0); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for capacity=0, got %v", err)
		}

		q, err := NewBoundedQueue(2)
		if err != nil {
			t.Fatalf("NewBoundedQueue: %v", err)
		}
		if err := q.Enqueue(Job{ID: "j1", Payload: "p1"}); err != nil {
			t.Fatalf("enqueue j1: %v", err)
		}
		if err := q.Enqueue(Job{ID: "j2", Payload: "p2"}); err != nil {
			t.Fatalf("enqueue j2: %v", err)
		}
		// 3rd enqueue must hit explicit backpressure immediately.
		if err := q.Enqueue(Job{ID: "j3", Payload: "p3"}); !errors.Is(err, ErrQueueFull) {
			t.Fatalf("expected ErrQueueFull at capacity, got %v", err)
		}
		if q.Len() != 2 {
			t.Fatalf("expected Len()==2, got %d", q.Len())
		}

		rng := rand.New(rand.NewPCG(5, 9))
		cfg := RetryConfig{MaxAttempts: 3, BaseDelay: 50 * time.Millisecond, MaxDelay: time.Second}

		// Process j1 -> succeeds FIFO.
		var processedIDs []string
		ok, err := q.ProcessNext(t.Context(), cfg, rng, nil, func(ctx context.Context, j Job) error {
			processedIDs = append(processedIDs, j.ID)
			return nil
		})
		if !ok || err != nil || len(processedIDs) != 1 || processedIDs[0] != "j1" {
			t.Fatalf("j1 processing mismatch: ok=%v err=%v ids=%v", ok, err, processedIDs)
		}

		// Process j2 -> permanently fails -> moved to DLQ with Attempts==3.
		fatalErr := errors.New("webhook 502 persistent")
		ok, err = q.ProcessNext(t.Context(), cfg, rng, func(error) bool { return true }, func(ctx context.Context, j Job) error {
			return fatalErr
		})
		if !ok || !errors.Is(err, fatalErr) {
			t.Fatalf("j2 expected (true, fatalErr), got (%v, %v)", ok, err)
		}
		dlq := q.DLQ()
		if len(dlq) != 1 || dlq[0].Job.ID != "j2" || dlq[0].Attempts != 3 {
			t.Fatalf("unexpected DLQ: %+v", dlq)
		}

		// Empty queue returns (false, nil).
		ok, err = q.ProcessNext(t.Context(), cfg, rng, nil, func(ctx context.Context, j Job) error { return nil })
		if ok || err != nil {
			t.Fatalf("empty queue expected (false, nil), got (%v, %v)", ok, err)
		}
	})
}
