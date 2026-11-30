//go:build ignore

package a06resilience

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

var (
	ErrNotImplemented  = errors.New("a06resilience: not implemented")
	ErrInvalidConfig   = errors.New("a06resilience: invalid config")
	ErrCircuitOpen     = errors.New("a06resilience: circuit open")
	ErrQueueFull       = errors.New("a06resilience: queue full")
	ErrBudgetExhausted = errors.New("a06resilience: retry budget exhausted")
)

type RetryBudget struct {
	mu     sync.Mutex
	tokens int
}

func NewRetryBudget(tokens int) *RetryBudget {
	if tokens < 0 {
		tokens = 0
	}
	return &RetryBudget{tokens: tokens}
}

func (b *RetryBudget) TryConsume() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tokens <= 0 {
		return false
	}
	b.tokens--
	return true
}

func (b *RetryBudget) Remaining() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tokens
}

type RetryConfig struct {
	MaxAttempts        int
	BaseDelay          time.Duration
	MaxDelay           time.Duration
	MaxRetriesInBudget int
	Budget             *RetryBudget
}

func FullJitterDelay(attempt int, base, maxDelay time.Duration, rng *rand.Rand) time.Duration {
	if base <= 0 || maxDelay <= 0 {
		return 0
	}
	if base > maxDelay {
		base = maxDelay
	}
	if attempt < 1 {
		attempt = 1
	}
	capDelay := base
	shifts := min(attempt-1, 62)
	for range shifts {
		if capDelay >= maxDelay/2 {
			capDelay = maxDelay
			break
		}
		capDelay *= 2
	}
	if capDelay > maxDelay {
		capDelay = maxDelay
	}
	var limit int64
	if capDelay == math.MaxInt64 {
		limit = math.MaxInt64
	} else {
		limit = int64(capDelay) + 1
	}
	if rng != nil {
		return time.Duration(rng.Int64N(limit))
	}
	return time.Duration(rand.Int64N(limit))
}

func validateRetryConfig(cfg RetryConfig) error {
	if cfg.MaxAttempts < 1 || cfg.BaseDelay <= 0 || cfg.MaxDelay < cfg.BaseDelay || cfg.MaxRetriesInBudget < 0 {
		return ErrInvalidConfig
	}
	return nil
}

func ExecuteWithRetry(
	ctx context.Context,
	cfg RetryConfig,
	rng *rand.Rand,
	isRetryable func(error) bool,
	fn func(context.Context) error,
) error {
	if fn == nil {
		return ErrInvalidConfig
	}
	if err := validateRetryConfig(cfg); err != nil {
		return err
	}

	retriesUsed := 0
	var lastErr error

	for attempt := 1; attempt <= cfg.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := fn(ctx)
		if err == nil {
			return nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// SEEDED MUTANT m1: ignores isRetryable predicate and retries permanent errors!
		_ = isRetryable
		if attempt == cfg.MaxAttempts {
			return err
		}
		if cfg.MaxRetriesInBudget > 0 && retriesUsed >= cfg.MaxRetriesInBudget {
			return fmt.Errorf("%w: %w", ErrBudgetExhausted, err)
		}
		if cfg.Budget != nil && !cfg.Budget.TryConsume() {
			return fmt.Errorf("%w: %w", ErrBudgetExhausted, err)
		}
		retriesUsed++
		delay := FullJitterDelay(attempt, cfg.BaseDelay, cfg.MaxDelay, rng)
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
		}
	}
	return lastErr
}

type CircuitState int

const (
	StateClosed CircuitState = iota
	StateOpen
	StateHalfOpen
)

func (s CircuitState) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

type CircuitBreaker struct {
	mu               sync.Mutex
	failureThreshold int
	cooldown         time.Duration
	state            CircuitState
	failures         int
	openedAt         time.Time
	probeInFlight    bool
}

func NewCircuitBreaker(failureThreshold int, cooldown time.Duration) (*CircuitBreaker, error) {
	if failureThreshold < 1 || cooldown <= 0 {
		return nil, ErrInvalidConfig
	}
	return &CircuitBreaker{
		failureThreshold: failureThreshold,
		cooldown:         cooldown,
		state:            StateClosed,
	}, nil
}

func (cb *CircuitBreaker) State() CircuitState {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == StateOpen && time.Since(cb.openedAt) >= cb.cooldown {
		return StateHalfOpen
	}
	return cb.state
}

func (cb *CircuitBreaker) Execute(fn func() error) error {
	if fn == nil {
		return ErrInvalidConfig
	}
	cb.mu.Lock()
	isProbe := false
	switch cb.state {
	case StateOpen:
		if time.Since(cb.openedAt) < cb.cooldown {
			cb.mu.Unlock()
			return ErrCircuitOpen
		}
		cb.state = StateHalfOpen
		cb.probeInFlight = true
		isProbe = true
	case StateHalfOpen:
		if cb.probeInFlight {
			cb.mu.Unlock()
			return ErrCircuitOpen
		}
		cb.probeInFlight = true
		isProbe = true
	case StateClosed:
	}
	cb.mu.Unlock()

	err := fn()

	cb.mu.Lock()
	defer cb.mu.Unlock()
	if isProbe {
		cb.probeInFlight = false
		if err == nil {
			cb.state = StateClosed
			cb.failures = 0
		} else {
			cb.state = StateOpen
			cb.openedAt = time.Now()
		}
		return err
	}
	if cb.state == StateClosed {
		if err == nil {
			cb.failures = 0
		} else {
			cb.failures++
			if cb.failures >= cb.failureThreshold {
				cb.state = StateOpen
				cb.openedAt = time.Now()
			}
		}
	}
	return err
}

type Job struct {
	ID      string
	Payload string
}

type DeadLetter struct {
	Job      Job
	Reason   string
	Attempts int
}

type BoundedQueue struct {
	mu       sync.Mutex
	capacity int
	items    []Job
	dlq      []DeadLetter
}

func NewBoundedQueue(capacity int) (*BoundedQueue, error) {
	if capacity < 1 {
		return nil, ErrInvalidConfig
	}
	return &BoundedQueue{
		capacity: capacity,
		items:    make([]Job, 0, capacity),
	}, nil
}

func (q *BoundedQueue) Enqueue(job Job) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) >= q.capacity {
		return ErrQueueFull
	}
	q.items = append(q.items, job)
	return nil
}

func (q *BoundedQueue) ProcessNext(
	ctx context.Context,
	cfg RetryConfig,
	rng *rand.Rand,
	isRetryable func(error) bool,
	worker func(context.Context, Job) error,
) (bool, error) {
	if worker == nil {
		return false, ErrInvalidConfig
	}
	if err := validateRetryConfig(cfg); err != nil {
		return false, err
	}
	q.mu.Lock()
	if len(q.items) == 0 {
		q.mu.Unlock()
		return false, nil
	}
	job := q.items[0]
	q.items = q.items[1:]
	q.mu.Unlock()

	attempts := 0
	err := ExecuteWithRetry(ctx, cfg, rng, isRetryable, func(c context.Context) error {
		attempts++
		return worker(c, job)
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			q.mu.Lock()
			q.dlq = append(q.dlq, DeadLetter{Job: job, Reason: err.Error(), Attempts: attempts})
			q.mu.Unlock()
		}
		return true, err
	}
	return true, nil
}

func (q *BoundedQueue) DLQ() []DeadLetter {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.dlq)
}

func (q *BoundedQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}
