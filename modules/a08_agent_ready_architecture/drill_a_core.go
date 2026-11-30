package a08architecture

import "errors"

// Sentinel errors defining the architectural fitness engine contract.
var (
	ErrNotImplemented = errors.New("a08architecture: not implemented")
	ErrParseFailed    = errors.New("a08architecture: go source parse failed")
)

// Standard architectural fitness rule identifiers.
const (
	RuleForbiddenImport   = "ARCH001"
	RuleWallClock         = "ARCH002"
	RuleSwallowedError    = "ARCH003"
	RuleFuncTooLong       = "ARCH004"
	RuleCyclomaticTooHigh = "ARCH005"
)

// ArchPolicy configures the static architectural fitness checks run over Go
// source files.
type ArchPolicy struct {
	// DomainPrefixes scopes ARCH001 (forbidden imports) and ARCH002 (wall-clock)
	// checks to files whose path starts with any prefix. When empty, all files
	// are treated as domain files.
	DomainPrefixes []string

	// ForbiddenImports lists Go import paths disallowed in domain files (ARCH001).
	ForbiddenImports []string

	// BanWallClock flags direct calls to time.Now() (including aliased/dot imports)
	// inside domain files (ARCH002).
	BanWallClock bool

	// BanSwallowedErrors flags empty `if err != nil {}` blocks and single-call
	// blank discards `_ = fn()` across analyzed files (ARCH003).
	BanSwallowedErrors bool

	// MaxFuncLines flags any FuncDecl whose inclusive line span exceeds this limit
	// when > 0 (ARCH004).
	MaxFuncLines int

	// MaxCyclomatic flags any FuncDecl whose cyclomatic complexity exceeds this
	// limit when > 0 (ARCH005).
	MaxCyclomatic int
}

// Violation represents a single architectural fitness rule failure.
type Violation struct {
	File        string
	Line        int
	Rule        string
	Message     string
	Remediation string
}

// FitnessReport summarizes the result of analyzing a set of Go source files.
type FitnessReport struct {
	Passed     bool
	Violations []Violation
}

// AnalyzeSources parses each Go source in files (in deterministic sorted
// filename order) using go/parser and go/ast, evaluates all enabled rules in
// policy, sorts Violations by (File, Line, Rule), and returns a FitnessReport.
func AnalyzeSources(files map[string]string, policy ArchPolicy) (FitnessReport, error) {
	return FitnessReport{}, ErrNotImplemented
}
