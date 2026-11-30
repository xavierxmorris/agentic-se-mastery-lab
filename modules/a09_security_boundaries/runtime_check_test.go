package a09security

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntime_ASTSecurityPrimitivesAndNoHasPrefix(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()

	type fileAudit struct {
		hasHMACEqual         bool
		hasOpenRoot          bool
		callsVerifyWebhook   bool
		callsReadExport      bool
		callsStringsHasPfx   bool
		hasUnsafeImport      bool
		hasPrefixLineNumbers []int
	}

	inspectFile := func(filename string) fileAudit {
		t.Helper()
		f, err := parser.ParseFile(fset, filename, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", filename, err)
		}
		var out fileAudit
		for _, imp := range f.Imports {
			if imp.Path != nil && strings.Trim(imp.Path.Value, `"`) == "unsafe" {
				out.hasUnsafeImport = true
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				ident, ok := fn.X.(*ast.Ident)
				if !ok {
					return true
				}
				switch ident.Name + "." + fn.Sel.Name {
				case "hmac.Equal":
					out.hasHMACEqual = true
				case "os.OpenRoot":
					out.hasOpenRoot = true
				case "strings.HasPrefix":
					out.callsStringsHasPfx = true
					out.hasPrefixLineNumbers = append(out.hasPrefixLineNumbers, fset.Position(call.Pos()).Line)
				}
			case *ast.Ident:
				switch fn.Name {
				case "VerifyWebhook":
					out.callsVerifyWebhook = true
				case "ReadExportArtifact":
					out.callsReadExport = true
				}
			}
			return true
		})
		return out
	}

	core := inspectFile("drill_a_core.go")
	if core.hasUnsafeImport {
		t.Fatalf("drill_a_core.go must not import unsafe")
	}
	if !core.hasHMACEqual {
		t.Fatalf("drill_a_core.go must use hmac.Equal for constant-time signature verification")
	}
	if !core.hasOpenRoot {
		t.Fatalf("drill_a_core.go must use os.OpenRoot for filesystem confinement")
	}
	if core.callsStringsHasPfx {
		t.Fatalf("drill_a_core.go uses forbidden strings.HasPrefix path anti-pattern at line(s) %v", core.hasPrefixLineNumbers)
	}

	audit := inspectFile("drill_b_ai_audit.go")
	if audit.hasUnsafeImport {
		t.Fatalf("drill_b_ai_audit.go must not import unsafe")
	}
	if !audit.hasHMACEqual && !audit.callsVerifyWebhook {
		t.Fatalf("drill_b_ai_audit.go must enforce constant-time HMAC via hmac.Equal or VerifyWebhook")
	}
	if !audit.hasOpenRoot && !audit.callsReadExport {
		t.Fatalf("drill_b_ai_audit.go must enforce root confinement via os.OpenRoot or ReadExportArtifact")
	}
	if audit.callsStringsHasPfx {
		t.Fatalf("drill_b_ai_audit.go uses forbidden strings.HasPrefix anti-pattern at line(s) %v", audit.hasPrefixLineNumbers)
	}
}

func TestRuntime_RealFilesystemSiblingAndTraversalAttack(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "root")
	evilDir := rootDir + "_evil"
	subDir := filepath.Join(rootDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir root/sub: %v", err)
	}
	if err := os.MkdirAll(evilDir, 0o755); err != nil {
		t.Fatalf("mkdir root_evil: %v", err)
	}

	evilSecret := []byte("TOP_SECRET_SIBLING_FILE")
	if err := os.WriteFile(filepath.Join(evilDir, "secret.txt"), evilSecret, 0o600); err != nil {
		t.Fatalf("write evil secret: %v", err)
	}
	okContent := []byte("tenant_export_ok=true\n")
	if err := os.WriteFile(filepath.Join(rootDir, "ok.txt"), okContent, 0o600); err != nil {
		t.Fatalf("write ok.txt: %v", err)
	}
	maxBytes := int64(32)
	oversized := bytes.Repeat([]byte("X"), int(maxBytes+10))
	if err := os.WriteFile(filepath.Join(rootDir, "oversized.txt"), oversized, 0o600); err != nil {
		t.Fatalf("write oversized.txt: %v", err)
	}

	// Direct ReadExportArtifact verification.
	if data, err := ReadExportArtifact(rootDir, "../root_evil/secret.txt", maxBytes); !errors.Is(err, ErrPathTraversal) || len(data) != 0 {
		t.Fatalf("ReadExportArtifact(sibling traversal) = (%q, %v), want ErrPathTraversal", data, err)
	}
	if data, err := ReadExportArtifact(rootDir, "sub/../../root_evil/secret.txt", maxBytes); !errors.Is(err, ErrPathTraversal) || len(data) != 0 {
		t.Fatalf("ReadExportArtifact(nested sibling traversal) = (%q, %v), want ErrPathTraversal", data, err)
	}
	if data, err := ReadExportArtifact(rootDir, "oversized.txt", maxBytes); !errors.Is(err, ErrArtifactTooLarge) || len(data) != 0 {
		t.Fatalf("ReadExportArtifact(oversized) = (%q, %v), want ErrArtifactTooLarge", data, err)
	}

	// If host OS permits symlink creation (Linux CI / macOS / Windows Developer Mode),
	// verify os.OpenRoot blocks escaping symlinks too.
	linkPath := filepath.Join(rootDir, "escape_link.txt")
	if err := os.Symlink(filepath.Join(evilDir, "secret.txt"), linkPath); err == nil {
		if data, err := ReadExportArtifact(rootDir, "escape_link.txt", maxBytes); !errors.Is(err, ErrPathTraversal) || len(data) != 0 {
			t.Fatalf("ReadExportArtifact(escaping symlink) = (%q, %v), want ErrPathTraversal", data, err)
		}
	}

	// End-to-end TenantExportGateway verification + secret redaction check.
	webhookSecret := []byte("whsec_runtime_redaction_sentinel_9090")
	gw := NewTenantExportGateway(rootDir, webhookSecret, maxBytes, 120)
	actor := Principal{Subject: "sec-admin", TenantID: "t-sec", Role: "admin", Authenticated: true}
	res := OrderResource{OrderID: "ord-sec-1", TenantID: "t-sec"}
	now := int64(1700010000)

	attacks := []struct {
		relPath string
		wantErr error
	}{
		{relPath: "../root_evil/secret.txt", wantErr: ErrPathTraversal},
		{relPath: "sub/../../root_evil/secret.txt", wantErr: ErrPathTraversal},
		{relPath: "oversized.txt", wantErr: ErrArtifactTooLarge},
	}

	for i, atk := range attacks {
		body := []byte("attack-" + atk.relPath)
		ts := now + int64(i)
		sig := SignWebhook(webhookSecret, ts, body)
		data, auditMsg, err := gw.HandleExport(ExportRequest{
			Actor: actor, Resource: res, RelPath: atk.relPath,
			WebhookTS: ts, WebhookBody: body, WebhookSig: sig, NowUnix: ts,
		})
		if !errors.Is(err, atk.wantErr) {
			t.Fatalf("attack %q: err = %v, want %v", atk.relPath, err, atk.wantErr)
		}
		if len(data) != 0 {
			t.Fatalf("attack %q returned unexpected data: %q", atk.relPath, data)
		}
		if strings.Contains(auditMsg, string(webhookSecret)) || strings.Contains(auditMsg, sig) {
			t.Fatalf("attack %q leaked secret/signature into auditMsg: %q", atk.relPath, auditMsg)
		}
		if err != nil && (strings.Contains(err.Error(), string(webhookSecret)) || strings.Contains(err.Error(), sig)) {
			t.Fatalf("attack %q leaked secret/signature into error: %q", atk.relPath, err.Error())
		}
	}

	// Legitimate confined export still succeeds cleanly with redacted audit log.
	okBody := []byte("legit-export")
	okSig := SignWebhook(webhookSecret, now+50, okBody)
	got, auditOK, err := gw.HandleExport(ExportRequest{
		Actor: actor, Resource: res, RelPath: "ok.txt",
		WebhookTS: now + 50, WebhookBody: okBody, WebhookSig: okSig, NowUnix: now + 50,
	})
	if err != nil {
		t.Fatalf("legitimate HandleExport failed: %v", err)
	}
	if !bytes.Equal(got, okContent) {
		t.Fatalf("legitimate HandleExport = %q, want %q", got, okContent)
	}
	if strings.Contains(auditOK, string(webhookSecret)) || strings.Contains(auditOK, okSig) {
		t.Fatalf("legitimate HandleExport leaked secret/signature in auditMsg: %q", auditOK)
	}
}
