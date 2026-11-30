package a03concurrency

import (
	"context"
	"testing"
)

// Replace and expand this starter file with at least 4 adversarial tests
// targeting Drill A invariants:
//  1. Bounded concurrency (peak active workers <= maxConcurrency)
//  2. Input order preservation under scrambled completion timings
//  3. Sibling cancellation and clean join on first task error
//  4. Zero leaked loser goroutines in RaceFirstSuccess (testing/synctest + goroutineleak)
func TestStarterDispatchBatchSmoke(t *testing.T) {
	tasks := []Task{
		{ID: "ord-1", Payload: "alpha"},
		{ID: "ord-2", Payload: "beta"},
	}
	got, err := DispatchBatch(context.Background(), 2, tasks, func(_ context.Context, task Task) (string, error) {
		return "done:" + task.Payload, nil
	})
	if err != nil {
		t.Fatalf("DispatchBatch returned unexpected error: %v", err)
	}
	if len(got) != len(tasks) {
		t.Fatalf("len(got) = %d, want %d", len(got), len(tasks))
	}
}
