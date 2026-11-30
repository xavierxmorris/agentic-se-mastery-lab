package a06resilience

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"testing/synctest"
	"time"
)

func TestAcceptanceB_IsRetryableHTTPClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"400 bad request", &HTTPError{StatusCode: 400, Msg: "bad payload"}, false},
		{"401 unauthorized", &HTTPError{StatusCode: 401, Msg: "unauthorized"}, false},
		{"403 forbidden", &HTTPError{StatusCode: 403, Msg: "forbidden"}, false},
		{"404 not found", &HTTPError{StatusCode: 404, Msg: "missing endpoint"}, false},
		{"422 unprocessable", &HTTPError{StatusCode: 422, Msg: "invalid schema"}, false},
		{"429 rate limited", &HTTPError{StatusCode: 429, Msg: "slow down"}, true},
		{"500 internal", &HTTPError{StatusCode: 500, Msg: "oops"}, true},
		{"502 bad gateway", &HTTPError{StatusCode: 502, Msg: "bad gw"}, true},
		{"503 unavailable", &HTTPError{StatusCode: 503, Msg: "overloaded"}, true},
		{"504 gateway timeout", &HTTPError{StatusCode: 504, Msg: "timeout"}, true},
		{"circuit open", ErrCircuitOpen, false},
		{"budget exhausted", ErrBudgetExhausted, false},
		{"context canceled", context.Canceled, false},
		{"transient network", errors.New("connection reset by peer"), true},
	}

	for _, tc := range cases {
		if got := IsRetryableHTTP(tc.err); got != tc.want {
			t.Errorf("%s: IsRetryableHTTP(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}

func TestAcceptanceB_WebhookSenderNo4xxRetryAndNo4xxBreakerTrip(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cb, err := NewCircuitBreaker(2, 15*time.Second)
		if err != nil {
			t.Fatalf("NewCircuitBreaker: %v", err)
		}
		rng := rand.New(rand.NewPCG(3, 5))
		cfg := RetryConfig{MaxAttempts: 5, BaseDelay: 500 * time.Millisecond, MaxDelay: 5 * time.Second}
		sender := NewWebhookSender(cfg, cb, rng)

		// Sending 4 consecutive 400/404 client errors must NEVER retry and NEVER trip breaker!
		for _, code := range []int{400, 404, 422, 401} {
			calls := 0
			start := time.Now()
			err := sender.Send(t.Context(), func(ctx context.Context) error {
				calls++
				return &HTTPError{StatusCode: code, Msg: "client error"}
			})
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != code {
				t.Fatalf("code %d: expected HTTPError, got %v", code, err)
			}
			if calls != 1 {
				t.Fatalf("HTTP %d must NOT be retried: got %d attempts", code, calls)
			}
			if time.Since(start) != 0 {
				t.Fatalf("HTTP %d must NOT sleep before failing: elapsed %v", code, time.Since(start))
			}
		}

		if cb.State() != StateClosed {
			t.Fatalf("4xx client errors must NOT trip circuit breaker, got state=%v", cb.State())
		}
	})
}

func TestAcceptanceB_WebhookSenderCircuitBreakerTripsAndFailsFast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cb, err := NewCircuitBreaker(2, 20*time.Second)
		if err != nil {
			t.Fatalf("NewCircuitBreaker: %v", err)
		}
		rng := rand.New(rand.NewPCG(19, 29))
		cfg := RetryConfig{MaxAttempts: 5, BaseDelay: 100 * time.Millisecond, MaxDelay: time.Second}
		sender := NewWebhookSender(cfg, cb, rng)

		// Two 503 responses trip breaker; 3rd attempt immediately hits ErrCircuitOpen without calling deliver again!
		deliverCalls := 0
		err = sender.Send(t.Context(), func(ctx context.Context) error {
			deliverCalls++
			return &HTTPError{StatusCode: 503, Msg: "unavailable"}
		})
		if !errors.Is(err, ErrCircuitOpen) {
			t.Fatalf("expected ErrCircuitOpen after tripping breaker, got %v", err)
		}
		if deliverCalls != 2 {
			t.Fatalf("expected deliver called exactly 2 times before circuit opened, got %d", deliverCalls)
		}
		if cb.State() != StateOpen {
			t.Fatalf("expected breaker StateOpen, got %v", cb.State())
		}

		// Subsequent Send while Open must fail fast with 0 deliver calls and 0 elapsed time.
		deliverCalls = 0
		start := time.Now()
		err = sender.Send(t.Context(), func(ctx context.Context) error {
			deliverCalls++
			return nil
		})
		if !errors.Is(err, ErrCircuitOpen) || deliverCalls != 0 || time.Since(start) != 0 {
			t.Fatalf("expected instant fail-fast ErrCircuitOpen: err=%v calls=%d elapsed=%v", err, deliverCalls, time.Since(start))
		}
	})
}

func TestAcceptanceB_WebhookSenderCancelsBackoffImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cb, err := NewCircuitBreaker(5, 30*time.Second)
		if err != nil {
			t.Fatalf("NewCircuitBreaker: %v", err)
		}

		// Pick a deterministic seed yielding a multi-second first jitter delay so cancellation happens mid-sleep.
		var seed uint64 = 1
		for s := uint64(1); s <= 64; s++ {
			if FullJitterDelay(1, 10*time.Second, 60*time.Second, rand.New(rand.NewPCG(s, 1))) >= 2*time.Second {
				seed = s
				break
			}
		}
		rng := rand.New(rand.NewPCG(seed, 1))
		cfg := RetryConfig{MaxAttempts: 4, BaseDelay: 10 * time.Second, MaxDelay: 60 * time.Second}
		sender := NewWebhookSender(cfg, cb, rng)

		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		done := make(chan error, 1)

		go func() {
			done <- sender.Send(ctx, func(c context.Context) error {
				calls++
				return &HTTPError{StatusCode: 503, Msg: "retry me"}
			})
		}()

		// Wait until sender is durably blocked inside backoff wait after attempt 1.
		synctest.Wait()
		cancelAt := time.Now()
		cancel()

		err = <-done
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if elapsed := time.Since(cancelAt); elapsed != 0 {
			t.Fatalf("sender ignored ctx.Done() during backoff sleep: slept %v after cancel", elapsed)
		}
		if calls != 1 {
			t.Fatalf("expected exactly 1 attempt before cancellation, got %d", calls)
		}
	})
}
