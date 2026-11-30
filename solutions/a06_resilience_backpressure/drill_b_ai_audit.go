package a06resilience

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
)

// HTTPError represents a non-2xx HTTP response returned by a webhook endpoint.
type HTTPError struct {
	StatusCode int
	Msg        string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("http %d: %s", e.StatusCode, e.Msg)
}

// IsRetryableHTTP returns true ONLY for HTTP 429, HTTP 5xx, and transient non-HTTP
// transport errors. It returns false for 4xx client errors (400/401/403/404/422),
// ErrCircuitOpen, ErrBudgetExhausted, ErrInvalidConfig, context.Canceled, and nil.
func IsRetryableHTTP(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrCircuitOpen) ||
		errors.Is(err, ErrBudgetExhausted) ||
		errors.Is(err, ErrInvalidConfig) ||
		errors.Is(err, context.Canceled) {
		return false
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode == 429 || (httpErr.StatusCode >= 500 && httpErr.StatusCode <= 599)
	}
	return true
}

// WebhookSender delivers OrderPulse webhooks with full-jitter backoff, context
// cancellation, strict HTTP error classification, and CircuitBreaker gating.
type WebhookSender struct {
	cfg     RetryConfig
	breaker *CircuitBreaker
	rng     *rand.Rand
}

// NewWebhookSender constructs a WebhookSender with retry configuration, circuit breaker, and RNG.
func NewWebhookSender(cfg RetryConfig, breaker *CircuitBreaker, rng *rand.Rand) *WebhookSender {
	return &WebhookSender{
		cfg:     cfg,
		breaker: breaker,
		rng:     rng,
	}
}

// Send delivers a webhook gated through CircuitBreaker and ExecuteWithRetry.
// Non-retryable 4xx client errors do not trigger retries and do not trip the
// circuit breaker; ErrCircuitOpen fails fast without retrying.
func (s *WebhookSender) Send(ctx context.Context, deliver func(context.Context) error) error {
	if deliver == nil {
		return ErrInvalidConfig
	}
	return ExecuteWithRetry(ctx, s.cfg, s.rng, IsRetryableHTTP, func(c context.Context) error {
		if s.breaker == nil {
			return deliver(c)
		}
		var clientErr error
		err := s.breaker.Execute(func() error {
			callErr := deliver(c)
			if callErr != nil && !IsRetryableHTTP(callErr) {
				// Non-retryable client error (e.g. 400/404): downstream is reachable;
				// do not count as a downstream outage in the circuit breaker.
				clientErr = callErr
				return nil
			}
			return callErr
		})
		if err != nil {
			return err
		}
		return clientErr
	})
}
