package a08architecture

import "testing"

func TestLearner_ForbiddenImportCatchesAliasedAndBlankImports(t *testing.T) {
	files := map[string]string{
		"domain/aliased.go": `package domain

import sysos "os"

func ReadEnv() string { return sysos.Getenv("SECRET") }
`,
		"adapters/ok.go": `package adapters

import "os"

func ReadEnv() string { return os.Getenv("PORT") }
`,
	}

	report, err := AnalyzeSources(files, ArchPolicy{
		DomainPrefixes:   []string{"domain/"},
		ForbiddenImports: []string{"os"},
	})
	if err != nil {
		t.Fatalf("AnalyzeSources failed: %v", err)
	}
	if report.Passed {
		t.Fatal("expected ARCH001 failure for aliased `import sysos \"os\"` in domain/")
	}
	if len(report.Violations) != 1 || report.Violations[0].Rule != RuleForbiddenImport || report.Violations[0].File != "domain/aliased.go" {
		t.Fatalf("unexpected violations: %+v", report.Violations)
	}
}

func TestLearner_WallClockDetectsTimeNowPlainAndAliased(t *testing.T) {
	files := map[string]string{
		"domain/plain_now.go": `package domain

import "time"

func Stamp() time.Time { return time.Now() }
`,
		"domain/aliased_now.go": `package domain

import clk "time"

func Stamp() clk.Time { return clk.Now() }
`,
		"domain/injected_clock.go": `package domain

import "time"

type Clock interface { Now() time.Time }

func Stamp(c Clock) time.Time { return c.Now() }
`,
	}

	report, err := AnalyzeSources(files, ArchPolicy{
		DomainPrefixes: []string{"domain/"},
		BanWallClock:   true,
	})
	if err != nil {
		t.Fatalf("AnalyzeSources failed: %v", err)
	}
	if report.Passed {
		t.Fatal("expected ARCH002 violations for time.Now() and clk.Now()")
	}
	if len(report.Violations) != 2 {
		t.Fatalf("expected exactly 2 ARCH002 violations (plain + aliased, zero false positives on Clock port), got %d: %+v", len(report.Violations), report.Violations)
	}
	for _, v := range report.Violations {
		if v.Rule != RuleWallClock {
			t.Fatalf("expected %s, got %+v", RuleWallClock, v)
		}
	}
}

func TestLearner_SwallowedErrorCatchesEmptyIfBlockAndBlankAssign(t *testing.T) {
	files := map[string]string{
		"domain/empty_if.go": `package domain

func fail() error { return nil }

func SwallowWithEmptyIf() {
	if err := fail(); err != nil {
	}
}
`,
		"domain/blank_discard.go": `package domain

func fail() error { return nil }

func SwallowWithBlank() {
	_ = fail()
}
`,
	}

	report, err := AnalyzeSources(files, ArchPolicy{
		BanSwallowedErrors: true,
	})
	if err != nil {
		t.Fatalf("AnalyzeSources failed: %v", err)
	}
	if report.Passed {
		t.Fatal("expected ARCH003 violations for empty if err != nil {} and _ = fail()")
	}
	if len(report.Violations) != 2 {
		t.Fatalf("expected 2 ARCH003 violations (both empty if block and blank assign), got %d: %+v", len(report.Violations), report.Violations)
	}
	if report.Violations[0].File != "domain/blank_discard.go" || report.Violations[1].File != "domain/empty_if.go" {
		t.Fatalf("expected deterministic sorted violations for both files, got %+v", report.Violations)
	}
	for _, v := range report.Violations {
		if v.Rule != RuleSwallowedError {
			t.Fatalf("expected %s, got %+v", RuleSwallowedError, v)
		}
	}
}

func TestLearner_CyclomaticCountsBooleanAndOrOperators(t *testing.T) {
	// Single `if` statement with 4 boolean operators -> complexity = 1 + 1(if) + 4(&&, ||) = 6.
	// A checker omitting &&/|| would falsely compute complexity = 2 and miss MaxCyclomatic = 4.
	files := map[string]string{
		"domain/bool_branch.go": `package domain

func Allow(a, b, c, d, e bool) bool {
	if a && b || c && d || e {
		return true
	}
	return false
}
`,
	}

	report, err := AnalyzeSources(files, ArchPolicy{
		MaxCyclomatic: 4,
	})
	if err != nil {
		t.Fatalf("AnalyzeSources failed: %v", err)
	}
	if report.Passed {
		t.Fatal("expected ARCH005 violation when && and || push cyclomatic complexity to 6 > 4")
	}
	if len(report.Violations) != 1 || report.Violations[0].Rule != RuleCyclomaticTooHigh {
		t.Fatalf("expected single ARCH005 violation, got %+v", report.Violations)
	}
}
