package a09security

import "testing"

// Replace this starter scaffold with >= 4 focused adversarial tests that:
//  1. Pass on your drill_a_core.go and drill_b_ai_audit.go implementation.
//  2. Kill 4/4 seeded mutants (m1..m4):
//     - m1: cross-tenant IDOR bypass for admin principals
//     - m2: missing webhook timestamp freshness skew check
//     - m3: missing webhook replay cache enforcement
//     - m4: path traversal escape outside rootDir / unbounded read
//
// Do NOT prefix your test names with TestAcceptance or TestRuntime.
func TestSecurityBoundariesStarter(t *testing.T) {
	t.Skip("write >= 4 adversarial security boundary tests covering AuthZ IDOR, HMAC skew, replay, and os.OpenRoot confinement")
}
