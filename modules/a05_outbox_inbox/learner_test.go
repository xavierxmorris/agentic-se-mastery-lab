package a05outbox

import (
	"path/filepath"
	"testing"
)

// Write at least 4 adversarial tests in this file that pass on your Drill A
// implementation and kill 4/4 seeded mutants in seeded_bugs/m1.go..m4.go:
//   - Atomic order+outbox rollback on beforeCommitHook crash (kills m1)
//   - Outbox event remains pending when RelayPending publish fails (kills m2)
//   - IdempotentInbox suppresses duplicate EventID redeliveries (kills m3)
//   - IdempotentInbox rejects stale out-of-order AggregateVersion events (kills m4)

func TestStarterPlaceholder(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "starter.wal.jsonl")
	_, err := OpenTransactionalStore(wal)
	if err == nil {
		t.Log("OpenTransactionalStore implemented")
	}
}
