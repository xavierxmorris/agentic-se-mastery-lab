package a06resilience

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"
)

// HTTPError represents a non-2xx HTTP response returned by a webhook endpoint.
type HTTPError struct {
	StatusCode int
	Msg        string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("http %d: %s", e.StatusCode, e.Msg)
}

// IsRetryableHTTP classifies whether an error from a webhook delivery should be retried.
//
// DRILL B (AI-DIFF AUDIT):
// BUG 1: Naively treats EVERY non-nil error as retryable (including 400/401/403/404/422
// client errors and ErrCircuitOpen!).
func IsRetryableHTTP(err error) bool {
	return err != nil
}

// WebhookSender delivers OrderPulse webhooks with retry, jitter, and circuit-breaker protection.
//
// DRILL B (AI-DIFF AUDIT):
// The AI-generated implementation below compiles cleanly but contains 4 classic
// production resilience defects:
//  1. IsRetryableHTTP retries 400/401/403/404/422 client errors and ErrCircuitOpen.
//  2. Send uses time.Sleep(BaseDelay * attempt) with no jitter, no MaxDelay cap,
//     and completely ignores ctx.Done() cancellation.
//  3. Send bypasses the CircuitBreaker entirely (never trips on 5xx, never fails fast on Open).
//  4. Even when wired to a breaker, 4xx client errors must NOT trip the circuit breaker
//     (the downstream server is healthy and rejected a bad request) and ErrCircuitOpen must never be retried.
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

// Send delivers a webhook using deliver with resilience controls.
func (s *WebhookSender) Send(ctx context.Context, deliver func(context.Context) error) error {
	if deliver == nil {
		return ErrInvalidConfig
	}
	attempts := s.cfg.MaxAttempts
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		// BUG 3: Completely ignores s.breaker!
		err := deliver(ctx)
		if err == nil {
			return nil
		}
		lastErr = err
		// BUG 1 & 4: Retries 400/404 client errors and ErrCircuitOpen!
		if !IsRetryableHTTP(err) {
			return err
		}
		if attempt < attempts {
			// BUG 2: Unjittered linear sleep, ignores MaxDelay cap and ctx.Done()!
			time.Sleep(s.cfg.BaseDelay * time.Duration(attempt))
		}
	}
	return lastErr
}
