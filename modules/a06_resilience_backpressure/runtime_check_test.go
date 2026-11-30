package a06resilience

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestRuntime_SynctestCircuitBreaker30sCooldownInstant(t *testing.T) {
	realStart := time.Now()

	synctest.Test(t, func(t *testing.T) {
		cb, err := NewCircuitBreaker(2, 30*time.Second)
		if err != nil {
			t.Fatalf("NewCircuitBreaker: %v", err)
		}
		down := errors.New("upstream 503")

		_ = cb.Execute(func() error { return down })
		_ = cb.Execute(func() error { return down })
		if cb.State() != StateOpen {
			t.Fatalf("expected StateOpen, got %v", cb.State())
		}

		// 29s into 30s cooldown: still Open.
		time.Sleep(29 * time.Second)
		if cb.State() != StateOpen {
			t.Fatalf("expected StateOpen at 29s, got %v", cb.State())
		}
		if err := cb.Execute(func() error { return nil }); !errors.Is(err, ErrCircuitOpen) {
			t.Fatalf("expected ErrCircuitOpen at 29s, got %v", err)
		}

		// Final 1s completes the 30s virtual cooldown -> HalfOpen -> Closed on probe success.
		time.Sleep(1 * time.Second)
		if cb.State() != StateHalfOpen {
			t.Fatalf("expected StateHalfOpen at 30s, got %v", cb.State())
		}
		if err := cb.Execute(func() error { return nil }); err != nil {
			t.Fatalf("probe execution failed: %v", err)
		}
		if cb.State() != StateClosed {
			t.Fatalf("expected StateClosed after probe success, got %v", cb.State())
		}
	})

	realElapsed := time.Since(realStart)
	t.Logf("30s virtual circuit-breaker cooldown ran in %v real wall time", realElapsed)
	if realElapsed > time.Second {
		t.Fatalf("30s virtual cooldown took too long in real wall time: %v", realElapsed)
	}
}

func TestRuntime_SynctestBackoffCanceledImmediately(t *testing.T) {
	realStart := time.Now()

	synctest.Test(t, func(t *testing.T) {
		// Select a deterministic seed whose attempt-1 full-jitter delay is >= 3s.
		var seed uint64 = 1
		for s := uint64(1); s <= 64; s++ {
			if FullJitterDelay(1, 10*time.Second, 60*time.Second, rand.New(rand.NewPCG(s, 7))) >= 3*time.Second {
				seed = s
				break
			}
		}
		rng := rand.New(rand.NewPCG(seed, 7))
		cfg := RetryConfig{
			MaxAttempts: 5,
			BaseDelay:   10 * time.Second,
			MaxDelay:    60 * time.Second,
		}

		ctx, cancel := context.WithCancel(t.Context())
		var attempts atomic.Int32
		done := make(chan error, 1)

		go func() {
			done <- ExecuteWithRetry(
				ctx,
				cfg,
				rng,
				func(error) bool { return true },
				func(context.Context) error {
					attempts.Add(1)
					return errors.New("transient timeout")
				},
			)
		}()

		// Wait until retry goroutine is durably blocked on timer/ctx select.
		synctest.Wait()
		cancelAt := time.Now()
		cancel()

		err := <-done
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if elapsed := time.Since(cancelAt); elapsed != 0 {
			t.Fatalf("backoff did not cancel immediately: virtual elapsed=%v", elapsed)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("expected 1 attempt before cancel, got %d", got)
		}
	})

	realElapsed := time.Since(realStart)
	t.Logf("multi-second backoff cancel ran in %v real wall time", realElapsed)
	if realElapsed > time.Second {
		t.Fatalf("synctest backoff cancellation took too long in real wall time: %v", realElapsed)
	}
}

func TestRuntime_SynctestHalfOpenSingleProbeExclusion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cb, err := NewCircuitBreaker(2, 30*time.Second)
		if err != nil {
			t.Fatalf("NewCircuitBreaker: %v", err)
		}

		// Trip breaker and advance virtual clock past cooldown.
		_ = cb.Execute(func() error { return errors.New("fail-1") })
		_ = cb.Execute(func() error { return errors.New("fail-2") })
		time.Sleep(30 * time.Second)

		probeEntered := make(chan struct{})
		releaseProbe := make(chan struct{})
		probeDone := make(chan error, 1)

		var executedProbes atomic.Int32

		// Goroutine 1 claims the single Half-Open probe slot and pauses inside fn.
		go func() {
			probeDone <- cb.Execute(func() error {
				executedProbes.Add(1)
				close(probeEntered)
				<-releaseProbe
				return nil
			})
		}()

		<-probeEntered

		// 9 concurrent callers hit the Half-Open breaker simultaneously; ALL 9 must get ErrCircuitOpen.
		const concurrentCallers = 9
		errs := make([]error, concurrentCallers)
		var wg sync.WaitGroup
		for i := range concurrentCallers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				errs[idx] = cb.Execute(func() error {
					executedProbes.Add(1)
					return nil
				})
			}(i)
		}
		wg.Wait()

		for i, e := range errs {
			if !errors.Is(e, ErrCircuitOpen) {
				t.Fatalf("concurrent caller %d expected ErrCircuitOpen while probe in flight, got %v", i, e)
			}
		}
		if got := executedProbes.Load(); got != 1 {
			t.Fatalf("expected exactly 1 Half-Open probe execution, got %d", got)
		}

		// Release the single probe; circuit closes cleanly.
		close(releaseProbe)
		if err := <-probeDone; err != nil {
			t.Fatalf("probe returned error: %v", err)
		}
		if cb.State() != StateClosed {
			t.Fatalf("expected StateClosed after single probe succeeded, got %v", cb.State())
		}
	})
}
