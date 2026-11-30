package a08architecture

import "testing"

// Replace and expand this starter file into at least 4 adversarial tests
// covering:
//  1. ARCH001 forbidden imports including aliased (`import sysos "os"`) and blank imports, plus DomainPrefixes scoping.
//  2. ARCH002 wall-clock `time.Now()` detection (plain and aliased) without false positives on injected Clock ports.
//  3. ARCH003 swallowed errors: BOTH empty `if err != nil {}` blocks AND `_ = fn()` blank discards.
//  4. ARCH004 function length AND ARCH005 cyclomatic complexity including `&&` and `||` boolean operators.

func TestLearner_StarterPlaceholder(t *testing.T) {
	if RuleForbiddenImport != "ARCH001" {
		t.Fatalf("unexpected rule constant: %s", RuleForbiddenImport)
	}
}
