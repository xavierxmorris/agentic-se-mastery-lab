package a09security

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAcceptanceB_GatewayBlocksCrossTenantAdminIDOR(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "exports")
	if err := os.MkdirAll(filepath.Join(rootDir, "tenant-beta"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "tenant-beta", "report.csv"), []byte("secret-beta-data"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	secret := []byte("whsec_super_confidential_key_777")
	gw := NewTenantExportGateway(rootDir, secret, 1024, 300)
	now := int64(1700001000)
	body := []byte(`{"order_id":"ord-beta-1"}`)
	sig := SignWebhook(secret, now, body)

	req := ExportRequest{
		Actor: Principal{
			Subject:       "admin-alpha",
			TenantID:      "tenant-alpha",
			Role:          "admin",
			Authenticated: true,
		},
		Resource: OrderResource{
			OrderID:  "ord-beta-1",
			TenantID: "tenant-beta",
		},
		RelPath:     "tenant-beta/report.csv",
		WebhookTS:   now,
		WebhookBody: body,
		WebhookSig:  sig,
		NowUnix:     now,
	}

	data, audit, err := gw.HandleExport(req)
	if !errors.Is(err, ErrCrossTenantDenied) {
		t.Fatalf("HandleExport(cross-tenant admin) err = %v, want ErrCrossTenantDenied (data=%q)", err, string(data))
	}
	if len(data) != 0 {
		t.Fatalf("HandleExport(cross-tenant admin) leaked data: %q", string(data))
	}
	assertNoSecretLeak(t, audit, err, string(secret), sig)
}

func TestAcceptanceB_GatewayEnforcesWebhookSkewAndReplay(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "exports")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	want := []byte("order_id,total\nord-10,5000\n")
	if err := os.WriteFile(filepath.Join(rootDir, "ord-10.csv"), want, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	secret := []byte("whsec_live_rotation_key_4422")
	gw := NewTenantExportGateway(rootDir, secret, 1024, 60)
	now := int64(1700002000)
	body := []byte(`{"export":"ord-10"}`)

	actor := Principal{Subject: "admin-1", TenantID: "tenant-a", Role: "admin", Authenticated: true}
	res := OrderResource{OrderID: "ord-10", TenantID: "tenant-a"}

	// Stale webhook rejected even with valid HMAC.
	staleTS := now - 120
	staleSig := SignWebhook(secret, staleTS, body)
	_, auditStale, err := gw.HandleExport(ExportRequest{
		Actor: actor, Resource: res, RelPath: "ord-10.csv",
		WebhookTS: staleTS, WebhookBody: body, WebhookSig: staleSig, NowUnix: now,
	})
	if !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("HandleExport(stale) err = %v, want ErrTimestampSkew", err)
	}
	assertNoSecretLeak(t, auditStale, err, string(secret), staleSig)

	// Valid first request succeeds.
	validSig := SignWebhook(secret, now, body)
	req := ExportRequest{
		Actor: actor, Resource: res, RelPath: "ord-10.csv",
		WebhookTS: now, WebhookBody: body, WebhookSig: validSig, NowUnix: now,
	}
	data, auditOK, err := gw.HandleExport(req)
	if err != nil {
		t.Fatalf("HandleExport(valid) unexpected error: %v", err)
	}
	if !bytes.Equal(data, want) {
		t.Fatalf("HandleExport(valid) data = %q, want %q", data, want)
	}
	assertNoSecretLeak(t, auditOK, err, string(secret), validSig)

	// Replaying the exact same request must be rejected.
	req.NowUnix = now + 5
	data2, auditReplay, err := gw.HandleExport(req)
	if !errors.Is(err, ErrReplayDetected) {
		t.Fatalf("HandleExport(replay) err = %v, want ErrReplayDetected (data=%q)", err, data2)
	}
	assertNoSecretLeak(t, auditReplay, err, string(secret), validSig)
}

func TestAcceptanceB_GatewayConfinesSiblingPrefixAndSizeLimit(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "exports")
	evilDir := rootDir + "_evil"
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	if err := os.MkdirAll(evilDir, 0o755); err != nil {
		t.Fatalf("mkdir evil: %v", err)
	}
	if err := os.WriteFile(filepath.Join(evilDir, "secret.txt"), []byte("SIBLING_SECRET"), 0o600); err != nil {
		t.Fatalf("write evil: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "huge.csv"), bytes.Repeat([]byte("A"), 200), 0o600); err != nil {
		t.Fatalf("write huge: %v", err)
	}

	secret := []byte("whsec_boundary_audit_secret_888")
	gw := NewTenantExportGateway(rootDir, secret, 64, 300)
	actor := Principal{Subject: "admin-1", TenantID: "tenant-a", Role: "admin", Authenticated: true}
	res := OrderResource{OrderID: "ord-99", TenantID: "tenant-a"}
	now := int64(1700003000)

	// Attack 1: sibling-directory prefix bypass (exports -> ../exports_evil/secret.txt).
	body1 := []byte(`{"attempt":"sibling"}`)
	sig1 := SignWebhook(secret, now, body1)
	data, audit, err := gw.HandleExport(ExportRequest{
		Actor: actor, Resource: res, RelPath: "../exports_evil/secret.txt",
		WebhookTS: now, WebhookBody: body1, WebhookSig: sig1, NowUnix: now,
	})
	if !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("HandleExport(sibling prefix attack) err = %v, want ErrPathTraversal (data=%q)", err, string(data))
	}
	if len(data) != 0 {
		t.Fatalf("sibling prefix attack returned bytes: %q", string(data))
	}
	assertNoSecretLeak(t, audit, err, string(secret), sig1)

	// Attack 2: oversized export exceeding maxBytes.
	body2 := []byte(`{"attempt":"oversize"}`)
	sig2 := SignWebhook(secret, now+1, body2)
	data, audit, err = gw.HandleExport(ExportRequest{
		Actor: actor, Resource: res, RelPath: "huge.csv",
		WebhookTS: now + 1, WebhookBody: body2, WebhookSig: sig2, NowUnix: now + 1,
	})
	if !errors.Is(err, ErrArtifactTooLarge) {
		t.Fatalf("HandleExport(oversized) err = %v, want ErrArtifactTooLarge", err)
	}
	if len(data) != 0 {
		t.Fatalf("oversized export returned bytes: %d", len(data))
	}
	assertNoSecretLeak(t, audit, err, string(secret), sig2)
}

func assertNoSecretLeak(t *testing.T, audit string, err error, secret, sig string) {
	t.Helper()
	if secret != "" && strings.Contains(audit, secret) {
		t.Fatalf("audit message leaked webhook secret: %q", audit)
	}
	if sig != "" && strings.Contains(audit, sig) {
		t.Fatalf("audit message leaked raw webhook signature: %q", audit)
	}
	if err != nil {
		errStr := err.Error()
		if secret != "" && strings.Contains(errStr, secret) {
			t.Fatalf("error string leaked webhook secret: %q", errStr)
		}
		if sig != "" && strings.Contains(errStr, sig) {
			t.Fatalf("error string leaked raw webhook signature: %q", errStr)
		}
	}
}
