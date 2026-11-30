package a04idempotency

import (
	"context"
	"testing"
)

// Replace and expand this starter file with at least 4 adversarial tests
// targeting Drill A invariants:
//  1. Payload hash conflict detection on replay / in-flight coalescing
//  2. Transient error recovery (failed executions must never poison the key)
//  3. Multi-tenant isolation for identical idempotency keys
//  4. Monotonic fencing token enforcement rejecting stale zombie workers
func TestStarterIdempotencySmoke(t *testing.T) {
	store := NewIdempotencyStore()
	out, err := store.Execute(context.Background(), "tenant-a", "key-1", "hash-1", func(_ context.Context) ([]byte, error) {
		return []byte("receipt-1"), nil
	})
	if err != nil {
		t.Fatalf("Execute returned unexpected error: %v", err)
	}
	if out.Replayed {
		t.Fatal("first execution must not be marked Replayed")
	}
}
