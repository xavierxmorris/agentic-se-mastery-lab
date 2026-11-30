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
	// ErrNotImplemented marks starter stubs that learners must implement in Drill A.
	ErrNotImplemented = errors.New("a06resilience: not implemented")
	// ErrInvalidConfig is returned when retry, breaker, or queue configuration is invalid.
	ErrInvalidConfig = errors.New("a06resilience: invalid config")
	// ErrCircuitOpen is returned immediately when the circuit breaker rejects a call.
	ErrCircuitOpen = errors.New("a06resilience: circuit open")
	// ErrQueueFull is returned immediately when BoundedQueue is at capacity (backpressure).
	ErrQueueFull = errors.New("a06resilience: queue full")
	// ErrBudgetExhausted is returned when a retry cannot proceed due to an exhausted retry budget.
	ErrBudgetExhausted = errors.New("a06resilience: retry budget exhausted")
)

// RetryBudget enforces a concurrency-safe shared token cap on retry attempts.
type RetryBudget struct {
	mu     sync.Mutex
	tokens int
}

// NewRetryBudget creates a RetryBudget initialized with tokens retry permits.
func NewRetryBudget(tokens int) *RetryBudget {
	if tokens < 0 {
		tokens = 0
	}
	return &RetryBudget{tokens: tokens}
}

// TryConsume consumes one retry token and reports whether a token was available.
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

// Remaining reports how many retry tokens remain.
func (b *RetryBudget) Remaining() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tokens
}

// RetryConfig controls exponential full-jitter retries and optional retry budgets.
type RetryConfig struct {
	MaxAttempts        int
	BaseDelay          time.Duration
	MaxDelay           time.Duration
	MaxRetriesInBudget int
	Budget             *RetryBudget
}

// FullJitterDelay computes an overflow-safe exponential full-jitter delay in
// [0, min(maxDelay, base * 2^(attempt-1))] using math/rand/v2.
// attempt is 1-based (1, 2, ...).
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

// ExecuteWithRetry invokes fn up to cfg.MaxAttempts times, retrying only when
// isRetryable(err) is true (or isRetryable == nil), respecting cfg.MaxRetriesInBudget
// and cfg.Budget, and sleeping with FullJitterDelay while honoring ctx.Done().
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
		if isRetryable != nil && !isRetryable(err) {
			return err
		}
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

// CircuitState represents the 3-state machine of a CircuitBreaker.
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

// CircuitBreaker protects downstream dependencies from cascading failure using
// a concurrency-safe Closed -> Open -> Half-Open state machine with single-probe admission.
type CircuitBreaker struct {
	mu               sync.Mutex
	failureThreshold int
	cooldown         time.Duration
	state            CircuitState
	failures         int
	openedAt         time.Time
	probeInFlight    bool
}

// NewCircuitBreaker constructs a CircuitBreaker that trips to StateOpen after
// failureThreshold consecutive failures and cools down for cooldown before admitting a probe.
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

// State returns the current state of the circuit breaker (accounting for elapsed cooldown).
func (cb *CircuitBreaker) State() CircuitState {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == StateOpen && time.Since(cb.openedAt) >= cb.cooldown {
		return StateHalfOpen
	}
	return cb.state
}

// Execute runs fn if permitted by the circuit state, returning ErrCircuitOpen fast
// when open or while another Half-Open probe is already in flight.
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

	completed := false
	defer func() {
		if !completed && isProbe {
			cb.mu.Lock()
			cb.probeInFlight = false
			cb.state = StateOpen
			cb.openedAt = time.Now()
			cb.mu.Unlock()
		}
	}()

	err := fn()
	completed = true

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

// Job represents an OrderPulse webhook delivery task.
type Job struct {
	ID      string
	Payload string
}

// DeadLetter records a permanently failed Job moved to the dead-letter queue (DLQ).
type DeadLetter struct {
	Job      Job
	Reason   string
	Attempts int
}

// BoundedQueue enforces explicit capacity backpressure and records permanent failures to a DLQ.
type BoundedQueue struct {
	mu       sync.Mutex
	capacity int
	items    []Job
	dlq      []DeadLetter
}

// NewBoundedQueue creates a FIFO BoundedQueue with maximum capacity items.
func NewBoundedQueue(capacity int) (*BoundedQueue, error) {
	if capacity < 1 {
		return nil, ErrInvalidConfig
	}
	return &BoundedQueue{
		capacity: capacity,
		items:    make([]Job, 0, capacity),
	}, nil
}

// Enqueue appends job to the FIFO queue or returns ErrQueueFull immediately if at capacity.
func (q *BoundedQueue) Enqueue(job Job) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) >= q.capacity {
		return ErrQueueFull
	}
	q.items = append(q.items, job)
	return nil
}

// ProcessNext dequeues the next FIFO job and executes worker via ExecuteWithRetry.
// If the queue is empty, returns (false, nil). If the job permanently fails (not
// context.Canceled), records a DeadLetter in DLQ and returns (true, err).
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
			q.dlq = append(q.dlq, DeadLetter{
				Job:      job,
				Reason:   err.Error(),
				Attempts: attempts,
			})
			q.mu.Unlock()
		}
		return true, err
	}
	return true, nil
}

// DLQ returns a snapshot slice of all dead-lettered jobs.
func (q *BoundedQueue) DLQ() []DeadLetter {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.dlq)
}

// Len returns the current number of pending jobs in the queue.
func (q *BoundedQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}
