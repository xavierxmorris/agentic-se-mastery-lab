package a09security

import "fmt"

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

// TenantExportGateway guards tenant order export downloads behind default-deny
// AuthZ, constant-time HMAC + replay-protected webhook verification, and os.OpenRoot confinement.
type TenantExportGateway struct {
	rootDir    string
	secret     []byte
	maxBytes   int64
	maxSkewSec int64
	replays    *ReplayCache
}

// NewTenantExportGateway creates a hardened gateway for exporting order artifacts.
func NewTenantExportGateway(rootDir string, secret []byte, maxBytes int64, maxSkewSec int64) *TenantExportGateway {
	return &TenantExportGateway{
		rootDir:    rootDir,
		secret:     append([]byte(nil), secret...),
		maxBytes:   maxBytes,
		maxSkewSec: maxSkewSec,
		replays:    NewReplayCache(),
	}
}

// HandleExport enforces tenant-scoped AuthZ, constant-time replay-checked webhook
// authentication, and root-confined bounded file reading with secret-free audit logs.
func (g *TenantExportGateway) HandleExport(req ExportRequest) ([]byte, string, error) {
	if err := AuthorizeOrderAccess(req.Actor, req.Resource, ActionExport); err != nil {
		audit := fmt.Sprintf(
			"export_denied subject=%s actor_tenant=%s resource_tenant=%s order=%s reason=%s",
			req.Actor.Subject,
			req.Actor.TenantID,
			req.Resource.TenantID,
			req.Resource.OrderID,
			err.Error(),
		)
		return nil, audit, err
	}

	if err := VerifyWebhook(
		g.secret,
		req.WebhookTS,
		req.WebhookBody,
		req.WebhookSig,
		req.NowUnix,
		g.maxSkewSec,
		g.replays,
	); err != nil {
		audit := fmt.Sprintf(
			"export_denied subject=%s tenant=%s order=%s reason=%s",
			req.Actor.Subject,
			req.Resource.TenantID,
			req.Resource.OrderID,
			err.Error(),
		)
		return nil, audit, err
	}

	data, err := ReadExportArtifact(g.rootDir, req.RelPath, g.maxBytes)
	if err != nil {
		audit := fmt.Sprintf(
			"export_denied subject=%s tenant=%s order=%s reason=%s",
			req.Actor.Subject,
			req.Resource.TenantID,
			req.Resource.OrderID,
			err.Error(),
		)
		return nil, audit, err
	}

	audit := fmt.Sprintf(
		"export_allowed subject=%s tenant=%s order=%s bytes=%d",
		req.Actor.Subject,
		req.Resource.TenantID,
		req.Resource.OrderID,
		len(data),
	)
	return data, audit, nil
}
