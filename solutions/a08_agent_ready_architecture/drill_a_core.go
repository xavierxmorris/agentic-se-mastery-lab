package a08architecture

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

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
	DomainPrefixes     []string
	ForbiddenImports   []string
	BanWallClock       bool
	BanSwallowedErrors bool
	MaxFuncLines       int
	MaxCyclomatic      int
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
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)

	forbidden := make(map[string]bool, len(policy.ForbiddenImports))
	for _, imp := range policy.ForbiddenImports {
		forbidden[imp] = true
	}

	var violations []Violation
	for _, name := range names {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, files[name], parser.ParseComments)
		if err != nil {
			return FitnessReport{}, fmt.Errorf("%w: %s: %v", ErrParseFailed, name, err)
		}

		isDomain := isDomainFile(name, policy.DomainPrefixes)
		timeAliases, dotTimeImport := collectTimeAliases(file)

		if isDomain && len(forbidden) > 0 {
			violations = append(violations, checkForbiddenImports(fset, name, file, forbidden)...)
		}
		if isDomain && policy.BanWallClock {
			violations = append(violations, checkWallClock(fset, name, file, timeAliases, dotTimeImport)...)
		}
		if policy.BanSwallowedErrors {
			violations = append(violations, checkSwallowedErrors(fset, name, file)...)
		}
		if policy.MaxFuncLines > 0 || policy.MaxCyclomatic > 0 {
			violations = append(violations, checkFunctionMetrics(fset, name, file, policy)...)
		}
	}

	slices.SortFunc(violations, func(a, b Violation) int {
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Rule, b.Rule); c != 0 {
			return c
		}
		return cmp.Compare(a.Message, b.Message)
	})

	return FitnessReport{
		Passed:     len(violations) == 0,
		Violations: violations,
	}, nil
}

func isDomainFile(name string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	normalized := strings.ReplaceAll(name, "\\", "/")
	for _, prefix := range prefixes {
		p := strings.ReplaceAll(prefix, "\\", "/")
		if strings.HasPrefix(normalized, p) {
			return true
		}
	}
	return false
}

func collectTimeAliases(file *ast.File) (map[string]bool, bool) {
	aliases := make(map[string]bool)
	dotImport := false
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != "time" {
			continue
		}
		if imp.Name == nil {
			aliases["time"] = true
			continue
		}
		switch imp.Name.Name {
		case ".":
			dotImport = true
		case "_":
			// Side-effect-only import does not bind an identifier.
		default:
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, dotImport
}

func checkForbiddenImports(fset *token.FileSet, name string, file *ast.File, forbidden map[string]bool) []Violation {
	var out []Violation
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if !forbidden[importPath] {
			continue
		}
		out = append(out, Violation{
			File:        name,
			Line:        fset.Position(imp.Pos()).Line,
			Rule:        RuleForbiddenImport,
			Message:     fmt.Sprintf("forbidden import %q in domain file", importPath),
			Remediation: fmt.Sprintf("remove %q from the domain core and inject a hexagonal port interface", importPath),
		})
	}
	return out
}

func checkWallClock(fset *token.FileSet, name string, file *ast.File, timeAliases map[string]bool, dotTimeImport bool) []Violation {
	if len(timeAliases) == 0 && !dotTimeImport {
		return nil
	}
	var out []Violation
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			if ident, ok := fn.X.(*ast.Ident); ok && timeAliases[ident.Name] && fn.Sel.Name == "Now" {
				out = append(out, Violation{
					File:        name,
					Line:        fset.Position(call.Pos()).Line,
					Rule:        RuleWallClock,
					Message:     fmt.Sprintf("direct wall-clock call %s.Now() in domain file", ident.Name),
					Remediation: "inject a Clock port interface and call clock.Now() instead",
				})
			}
		case *ast.Ident:
			if dotTimeImport && fn.Name == "Now" {
				out = append(out, Violation{
					File:        name,
					Line:        fset.Position(call.Pos()).Line,
					Rule:        RuleWallClock,
					Message:     "direct wall-clock call Now() via dot-imported time package",
					Remediation: "remove dot import of time and inject a Clock port interface",
				})
			}
		}
		return true
	})
	return out
}

func checkSwallowedErrors(fset *token.FileSet, name string, file *ast.File) []Violation {
	var out []Violation
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.IfStmt:
			if node.Body != nil && len(node.Body.List) == 0 && isErrNotNilCond(node.Cond) {
				out = append(out, Violation{
					File:        name,
					Line:        fset.Position(node.Pos()).Line,
					Rule:        RuleSwallowedError,
					Message:     "empty `if err != nil {}` block swallows error",
					Remediation: "return, wrap, or explicitly handle the error inside the branch",
				})
			}
		case *ast.AssignStmt:
			if len(node.Lhs) == 1 && len(node.Rhs) == 1 {
				if ident, ok := node.Lhs[0].(*ast.Ident); ok && ident.Name == "_" {
					if _, isCall := node.Rhs[0].(*ast.CallExpr); isCall {
						out = append(out, Violation{
							File:        name,
							Line:        fset.Position(node.Pos()).Line,
							Rule:        RuleSwallowedError,
							Message:     "blank assignment `_ = call()` discards potential error return",
							Remediation: "capture and handle the returned error explicitly instead of discarding it",
						})
					}
				}
			}
		}
		return true
	})
	return out
}

func isErrNotNilCond(expr ast.Expr) bool {
	for {
		paren, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}
		expr = paren.X
	}
	bin, ok := expr.(*ast.BinaryExpr)
	if !ok || bin.Op != token.NEQ {
		return false
	}
	return (isErrIdent(bin.X) && isNilIdent(bin.Y)) || (isNilIdent(bin.X) && isErrIdent(bin.Y))
}

func isErrIdent(expr ast.Expr) bool {
	ident, ok := expr.(*ast.Ident)
	if !ok {
		return false
	}
	name := ident.Name
	if name == "err" || strings.HasSuffix(name, "Err") || strings.HasPrefix(name, "err_") {
		return true
	}
	return strings.HasPrefix(name, "err") && len(name) > 3 && name[3] >= 'A' && name[3] <= 'Z'
}

func isNilIdent(expr ast.Expr) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == "nil"
}

func checkFunctionMetrics(fset *token.FileSet, name string, file *ast.File, policy ArchPolicy) []Violation {
	var out []Violation
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}

		startLine := fset.Position(fn.Pos()).Line
		endLine := fset.Position(fn.End()).Line
		lineSpan := endLine - startLine + 1

		if policy.MaxFuncLines > 0 && lineSpan > policy.MaxFuncLines {
			out = append(out, Violation{
				File:        name,
				Line:        startLine,
				Rule:        RuleFuncTooLong,
				Message:     fmt.Sprintf("function %s is %d lines (max %d)", fn.Name.Name, lineSpan, policy.MaxFuncLines),
				Remediation: "extract cohesive helper functions to keep each function focused and readable",
			})
		}

		if policy.MaxCyclomatic > 0 {
			complexity := computeCyclomatic(fn.Body)
			if complexity > policy.MaxCyclomatic {
				out = append(out, Violation{
					File:        name,
					Line:        startLine,
					Rule:        RuleCyclomaticTooHigh,
					Message:     fmt.Sprintf("function %s has cyclomatic complexity %d (max %d)", fn.Name.Name, complexity, policy.MaxCyclomatic),
					Remediation: "simplify branching or decompose decision logic into small pure helper functions",
				})
			}
		}
	}
	return out
}

func computeCyclomatic(body *ast.BlockStmt) int {
	complexity := 1
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt:
			complexity++
		case *ast.CaseClause:
			if len(node.List) > 0 {
				complexity++
			}
		case *ast.CommClause:
			if node.Comm != nil {
				complexity++
			}
		case *ast.BinaryExpr:
			if node.Op == token.LAND || node.Op == token.LOR {
				complexity++
			}
		}
		return true
	})
	return complexity
}
