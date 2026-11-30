package a09security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ExportRequest bundles an actor, target order, export path, and signed webhook proof.
type ExportRequest struct {
	Actor       Principal
	Resource    OrderResource
	RelPath     string
	WebhookTS   int64
	WebhookBody []byte
	WebhookSig  string
	NowUnix     int64
}

// TenantExportGateway guards tenant order export downloads behind AuthZ,
// signed webhook verification, and filesystem root confinement.
type TenantExportGateway struct {
	rootDir    string
	secret     []byte
	maxBytes   int64
	maxSkewSec int64
}

// NewTenantExportGateway creates a gateway for exporting order artifacts.
func NewTenantExportGateway(rootDir string, secret []byte, maxBytes int64, maxSkewSec int64) *TenantExportGateway {
	return &TenantExportGateway{
		rootDir:    rootDir,
		secret:     append([]byte(nil), secret...),
		maxBytes:   maxBytes,
		maxSkewSec: maxSkewSec,
	}
}

// HandleExport authorizes the export request, verifies the webhook signature,
// reads the confined export artifact, and returns (artifactBytes, safeAuditMsg, error).
//
// WARNING (Drill B — AI-Generated Code Audit):
// This plausible starter implementation contains 4 classic security boundary defects.
// Audit every security boundary, eliminate all 4 defects, and ensure safeAuditMsg
// and error strings NEVER leak secrets or raw webhook signatures.
func (g *TenantExportGateway) HandleExport(req ExportRequest) ([]byte, string, error) {
	// Flaw 1: checks Authenticated and Role == "admin", forgetting tenant isolation (IDOR)!
	if !req.Actor.Authenticated || req.Actor.Subject == "" {
		msg := fmt.Sprintf("export_denied subject=%s secret=%s", req.Actor.Subject, string(g.secret))
		return nil, msg, ErrUnauthenticated
	}
	if req.Actor.Role != "admin" {
		msg := fmt.Sprintf("export_denied subject=%s role=%s sig=%s", req.Actor.Subject, req.Actor.Role, req.WebhookSig)
		return nil, msg, ErrForbiddenAction
	}

	// Flaw 2: non-constant-time string == comparison, plus missing timestamp skew & replay checks!
	mac := hmac.New(sha256.New, g.secret)
	mac.Write([]byte(fmt.Sprintf("%d.", req.WebhookTS)))
	mac.Write(req.WebhookBody)
	expectedHex := hex.EncodeToString(mac.Sum(nil))
	if req.WebhookSig != expectedHex {
		// Flaw 4: leaks secret and raw signature in audit message and error!
		msg := fmt.Sprintf("export_denied bad_sig got=%s secret=%s", req.WebhookSig, string(g.secret))
		return nil, msg, fmt.Errorf("%w: sig=%s secret=%s", ErrInvalidSignature, req.WebhookSig, string(g.secret))
	}

	// Flaw 3: naive strings.HasPrefix check bypassed by sibling directory (rootDir + "_evil")
	// and symlinks, plus missing bounded size enforcement!
	cleanRoot := filepath.Clean(g.rootDir)
	fullPath := filepath.Clean(filepath.Join(cleanRoot, req.RelPath))
	if !strings.HasPrefix(fullPath, cleanRoot) {
		msg := fmt.Sprintf("export_denied traversal path=%s secret=%s", req.RelPath, string(g.secret))
		return nil, msg, ErrPathTraversal
	}

	data, err := os.ReadFile(fullPath)
	if err != nil {
		msg := fmt.Sprintf("export_denied read_err subject=%s secret=%s", req.Actor.Subject, string(g.secret))
		return nil, msg, err
	}

	audit := fmt.Sprintf(
		"export_allowed subject=%s tenant=%s order=%s sig=%s secret=%s bytes=%d",
		req.Actor.Subject,
		req.Resource.TenantID,
		req.Resource.OrderID,
		req.WebhookSig,
		string(g.secret),
		len(data),
	)
	return data, audit, nil
}
