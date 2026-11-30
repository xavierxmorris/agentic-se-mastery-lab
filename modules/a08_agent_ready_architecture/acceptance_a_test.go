package a08architecture

import (
	"errors"
	"strings"
	"testing"
)

func TestAcceptanceA_ForbiddenImportsAndDomainScoping(t *testing.T) {
	files := map[string]string{
		"domain/order.go": `package domain

import (
	sysos "os"
	_ "database/sql"
	"net/http"
)

func Load() string {
	_ = http.MethodGet
	return sysos.Getenv("X")
}
`,
		"adapters/http_adapter.go": `package adapters

import (
	"net/http"
	"os"
)

func Port() string {
	_ = http.MethodGet
	return os.Getenv("PORT")
}
`,
	}

	policy := ArchPolicy{
		DomainPrefixes:   []string{"domain/"},
		ForbiddenImports: []string{"os", "database/sql", "net/http"},
	}

	report, err := AnalyzeSources(files, policy)
	if err != nil {
		t.Fatalf("AnalyzeSources error: %v", err)
	}
	if report.Passed {
		t.Fatal("expected report.Passed == false for forbidden imports in domain/")
	}

	var domainImports []Violation
	for _, v := range report.Violations {
		if v.File == "adapters/http_adapter.go" {
			t.Fatalf("non-domain adapter file should not trigger ARCH001: %+v", v)
		}
		if v.Rule == RuleForbiddenImport {
			domainImports = append(domainImports, v)
		}
	}
	if len(domainImports) != 3 {
		t.Fatalf("expected 3 ARCH001 violations (plain, aliased, blank), got %d: %+v", len(domainImports), domainImports)
	}

	// Syntax error must return ErrParseFailed.
	_, err = AnalyzeSources(map[string]string{"domain/broken.go": "package domain\nfunc ("}, policy)
	if !errors.Is(err, ErrParseFailed) {
		t.Fatalf("expected ErrParseFailed on syntax error, got %v", err)
	}
}

func TestAcceptanceA_WallClockDetectionAndClockPortNoFalsePositive(t *testing.T) {
	files := map[string]string{
		"domain/bad_clock.go": `package domain

import clk "time"

func Stamp() clk.Time {
	return clk.Now()
}
`,
		"domain/good_clock.go": `package domain

import "time"

type Clock interface {
	Now() time.Time
}

type Service struct {
	clock Clock
}

func (s *Service) Stamp(c Clock) time.Time {
	_ = c.Now()
	return s.clock.Now()
}
`,
		"adapters/system_clock.go": `package adapters

import "time"

func RealNow() time.Time {
	return time.Now()
}
`,
	}

	policy := ArchPolicy{
		DomainPrefixes: []string{"domain/"},
		BanWallClock:   true,
	}

	report, err := AnalyzeSources(files, policy)
	if err != nil {
		t.Fatalf("AnalyzeSources error: %v", err)
	}
	if report.Passed {
		t.Fatal("expected ARCH002 violation for aliased clk.Now()")
	}
	if len(report.Violations) != 1 {
		t.Fatalf("expected exactly 1 ARCH002 violation, got %d: %+v", len(report.Violations), report.Violations)
	}
	v := report.Violations[0]
	if v.File != "domain/bad_clock.go" || v.Rule != RuleWallClock || v.Line != 6 {
		t.Fatalf("unexpected violation: %+v", v)
	}
}

func TestAcceptanceA_SwallowedErrorsDetection(t *testing.T) {
	files := map[string]string{
		"service.go": `package svc

import "errors"

func work() error { return errors.New("boom") }

func BadEmptyIf() {
	err := work()
	if err != nil {
	}
}

func BadBlankAssign() {
	_ = work()
}

func GoodHandled() error {
	if err := work(); err != nil {
		return err
	}
	return nil
}
`,
	}

	report, err := AnalyzeSources(files, ArchPolicy{BanSwallowedErrors: true})
	if err != nil {
		t.Fatalf("AnalyzeSources error: %v", err)
	}
	if report.Passed {
		t.Fatal("expected ARCH003 violations for swallowed errors")
	}
	if len(report.Violations) != 2 {
		t.Fatalf("expected 2 ARCH003 violations (empty if + blank assign), got %d: %+v", len(report.Violations), report.Violations)
	}
	for _, v := range report.Violations {
		if v.Rule != RuleSwallowedError {
			t.Fatalf("expected %s, got %+v", RuleSwallowedError, v)
		}
		if v.Message == "" || v.Remediation == "" {
			t.Fatalf("violation missing Message/Remediation: %+v", v)
		}
	}
}

func TestAcceptanceA_FuncLengthCyclomaticAndDeterministicSort(t *testing.T) {
	// Generate a 21-line function to exceed MaxFuncLines = 18.
	var sb strings.Builder
	sb.WriteString("package metrics\n\nfunc LongFunc() int {\n")
	for range 9 {
		sb.WriteString("\tx := 1\n\t_ = x\n")
	}
	sb.WriteString("\treturn 0\n}\n")

	// 16-line function (<= 18) with cyclomatic complexity = 1 + 1(if) + 2(&&, ||) + 1(for) + 2(cases, default ignored) = 7.
	complexSrc := `package metrics

func ComplexDecision(a, b, c bool, n int) int {
	if a && b || c {
		return 1
	}
	for i := 0; i < n; i++ {
		switch i {
		case 1:
			return 2
		case 2:
			return 3
		default:
			continue
		}
	}
	return 0
}
`

	files := map[string]string{
		"z_complex.go": complexSrc,
		"a_long.go":    sb.String(),
	}

	// With MaxFuncLines = 18 and MaxCyclomatic = 6:
	// - a_long.go (21 lines, complexity 1) triggers only ARCH004.
	// - z_complex.go (16 lines, complexity 7) triggers only ARCH005.
	report, err := AnalyzeSources(files, ArchPolicy{
		MaxFuncLines:  18,
		MaxCyclomatic: 6,
	})
	if err != nil {
		t.Fatalf("AnalyzeSources error: %v", err)
	}
	if report.Passed {
		t.Fatal("expected ARCH004 and ARCH005 violations")
	}
	if len(report.Violations) != 2 {
		t.Fatalf("expected 2 violations, got %d: %+v", len(report.Violations), report.Violations)
	}
	// Sorted by (File, Line, Rule): a_long.go comes before z_complex.go.
	if report.Violations[0].File != "a_long.go" || report.Violations[0].Rule != RuleFuncTooLong {
		t.Fatalf("expected first violation to be a_long.go ARCH004, got %+v", report.Violations[0])
	}
	if report.Violations[1].File != "z_complex.go" || report.Violations[1].Rule != RuleCyclomaticTooHigh {
		t.Fatalf("expected second violation to be z_complex.go ARCH005, got %+v", report.Violations[1])
	}

	// Exact boundary check: MaxCyclomatic = 7 must pass ComplexDecision cleanly.
	boundaryReport, err := AnalyzeSources(map[string]string{"z_complex.go": complexSrc}, ArchPolicy{
		MaxCyclomatic: 7,
	})
	if err != nil {
		t.Fatalf("boundary AnalyzeSources error: %v", err)
	}
	if !boundaryReport.Passed {
		t.Fatalf("expected complexity 7 to pass MaxCyclomatic=7, got violations: %+v", boundaryReport.Violations)
	}
}
