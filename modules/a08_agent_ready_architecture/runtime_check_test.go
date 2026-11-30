package a08architecture

import (
	"os"
	"reflect"
	"testing"
)

func TestRuntime_SelfDogfoodingDrillBArchitecturalFitness(t *testing.T) {
	srcBytes, err := os.ReadFile("drill_b_ai_audit.go")
	if err != nil {
		t.Fatalf("failed to read drill_b_ai_audit.go: %v", err)
	}

	policy := ArchPolicy{
		ForbiddenImports:   []string{"os", "net/http", "database/sql", "os/exec"},
		BanWallClock:       true,
		BanSwallowedErrors: true,
		MaxFuncLines:       45,
		MaxCyclomatic:      8,
	}

	report, err := AnalyzeSources(map[string]string{
		"drill_b_ai_audit.go": string(srcBytes),
	}, policy)
	if err != nil {
		t.Fatalf("AnalyzeSources failed on drill_b_ai_audit.go: %v", err)
	}
	if !report.Passed || len(report.Violations) > 0 {
		for _, v := range report.Violations {
			t.Errorf("[%s] %s:%d: %s (fix: %s)", v.Rule, v.File, v.Line, v.Message, v.Remediation)
		}
		t.Fatalf("drill_b_ai_audit.go failed self-dogfooding architectural fitness check with %d violation(s)", len(report.Violations))
	}
}

func TestRuntime_DeterministicReportOrdering(t *testing.T) {
	files := map[string]string{
		"domain/c.go": `package domain
import "net/http"
func C() { _ = http.MethodGet }
`,
		"domain/a.go": `package domain
import t "time"
import "os"
func A() {
	_ = os.Getenv("K")
	_ = t.Now()
}
`,
		"domain/b.go": `package domain
func work() error { return nil }
func B(x, y, z bool) {
	if err := work(); err != nil {
	}
	if x && y || z {
		_ = work()
	}
}
`,
	}

	policy := ArchPolicy{
		DomainPrefixes:     []string{"domain/"},
		ForbiddenImports:   []string{"os", "net/http"},
		BanWallClock:       true,
		BanSwallowedErrors: true,
		MaxCyclomatic:      3,
	}

	baseline, err := AnalyzeSources(files, policy)
	if err != nil {
		t.Fatalf("baseline AnalyzeSources error: %v", err)
	}
	if baseline.Passed || len(baseline.Violations) < 5 {
		t.Fatalf("expected >=5 violations in fixture, got %+v", baseline)
	}

	for i := range 20 {
		got, err := AnalyzeSources(files, policy)
		if err != nil {
			t.Fatalf("iteration %d error: %v", i, err)
		}
		if !reflect.DeepEqual(baseline, got) {
			t.Fatalf("non-deterministic fitness report on iteration %d:\nwant: %+v\ngot : %+v", i, baseline, got)
		}
	}
}
