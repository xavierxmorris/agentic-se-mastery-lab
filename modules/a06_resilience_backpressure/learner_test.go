package a06resilience

import (
	"math/rand/v2"
	"testing"
	"time"
)

// Write at least 4 adversarial tests in this file that pass on your Drill A
// implementation and kill 4/4 seeded mutants in seeded_bugs/m1.go..m4.go:
//   - ExecuteWithRetry stops immediately on non-retryable errors (kills m1)
//   - FullJitterDelay exhibits jitter + exponential growth + MaxDelay cap (kills m2)
//   - CircuitBreaker transitions Open -> HalfOpen -> Closed after cooldown (kills m3)
//   - BoundedQueue enforces capacity backpressure (ErrQueueFull) & records DLQ (kills m4)

func TestStarterPlaceholder(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	_ = FullJitterDelay(1, 10*time.Millisecond, time.Second, rng)
}
