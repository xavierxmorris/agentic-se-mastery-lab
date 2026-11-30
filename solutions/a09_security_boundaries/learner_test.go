package a09security

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuthZBlocksCrossTenantAdminIDOR(t *testing.T) {
	t.Parallel()

	adminAlpha := Principal{
		Subject:       "alice-admin",
		TenantID:      "tenant-alpha",
		Role:          "admin",
		Authenticated: true,
	}
	betaOrder := OrderResource{OrderID: "ord-beta-99", TenantID: "tenant-beta"}

	for _, action := range []Action{ActionRead, ActionCancel, ActionExport} {
		err := AuthorizeOrderAccess(adminAlpha, betaOrder, action)
		if !errors.Is(err, ErrCrossTenantDenied) {
			t.Fatalf("admin cross-tenant %q: err = %v, want ErrCrossTenantDenied", action, err)
		}
	}

	ownOrder := OrderResource{OrderID: "ord-alpha-1", TenantID: "tenant-alpha"}
	if err := AuthorizeOrderAccess(adminAlpha, ownOrder, ActionExport); err != nil {
		t.Fatalf("admin own-tenant export failed: %v", err)
	}
}

func TestWebhookRejectsStaleAndFutureTimestamps(t *testing.T) {
	t.Parallel()

	secret := []byte("whsec_skew_guard_123")
	body := []byte(`{"order_id":"ord-7"}`)
	now := int64(1700005000)
	maxSkew := int64(300)

	staleTS := now - maxSkew - 5
	if err := VerifyWebhook(secret, staleTS, body, SignWebhook(secret, staleTS, body), now, maxSkew, nil); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("stale timestamp: err = %v, want ErrTimestampSkew", err)
	}

	futureTS := now + maxSkew + 5
	if err := VerifyWebhook(secret, futureTS, body, SignWebhook(secret, futureTS, body), now, maxSkew, nil); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("future timestamp: err = %v, want ErrTimestampSkew", err)
	}

	if err := VerifyWebhook(secret, now, body, SignWebhook(secret, now, body), now, maxSkew, nil); err != nil {
		t.Fatalf("fresh timestamp failed: %v", err)
	}
}

func TestWebhookRejectsReplayedDelivery(t *testing.T) {
	t.Parallel()

	secret := []byte("whsec_replay_guard_456")
	body := []byte(`{"event":"export.requested"}`)
	now := int64(1700006000)
	sig := SignWebhook(secret, now, body)
	cache := NewReplayCache()

	if err := VerifyWebhook(secret, now, body, sig, now, 300, cache); err != nil {
		t.Fatalf("first webhook delivery failed: %v", err)
	}
	if err := VerifyWebhook(secret, now, body, sig, now+10, 300, cache); !errors.Is(err, ErrReplayDetected) {
		t.Fatalf("replayed webhook delivery: err = %v, want ErrReplayDetected", err)
	}
	if err := VerifyWebhook(secret, now, body, strings.ToUpper(sig), now+10, 300, cache); !errors.Is(err, ErrReplayDetected) {
		t.Fatalf("replayed uppercase hex webhook: err = %v, want ErrReplayDetected", err)
	}
}

func TestReadExportArtifactBlocksTraversalAndOversize(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(tmp, "outside.txt"), []byte("OUTSIDE"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(evilDir, "secret.txt"), []byte("SIBLING"), 0o600); err != nil {
		t.Fatalf("write sibling: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "good.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("write good: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "big.txt"), bytes.Repeat([]byte("Z"), 64), 0o600); err != nil {
		t.Fatalf("write big: %v", err)
	}

	if _, err := ReadExportArtifact(rootDir, "../outside.txt", 128); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("parent traversal: err = %v, want ErrPathTraversal", err)
	}
	if _, err := ReadExportArtifact(rootDir, "../exports_evil/secret.txt", 128); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("sibling traversal: err = %v, want ErrPathTraversal", err)
	}
	if _, err := ReadExportArtifact(rootDir, "big.txt", 16); !errors.Is(err, ErrArtifactTooLarge) {
		t.Fatalf("oversize artifact: err = %v, want ErrArtifactTooLarge", err)
	}
	got, err := ReadExportArtifact(rootDir, "good.txt", 16)
	if err != nil || string(got) != "hello" {
		t.Fatalf("valid artifact: (%q, %v), want (\"hello\", nil)", got, err)
	}
}

func TestTenantExportGatewayRedactsSecretsAndEnforcesAllBoundaries(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "exports")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "order.csv"), []byte("id,amt\n1,500\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	secret := []byte("whsec_never_log_this_value")
	gw := NewTenantExportGateway(rootDir, secret, 128, 60)
	now := int64(1700007000)
	body := []byte(`{"id":"1"}`)
	sig := SignWebhook(secret, now, body)

	req := ExportRequest{
		Actor:       Principal{Subject: "admin-a", TenantID: "t1", Role: "admin", Authenticated: true},
		Resource:    OrderResource{OrderID: "1", TenantID: "t1"},
		RelPath:     "order.csv",
		WebhookTS:   now,
		WebhookBody: body,
		WebhookSig:  sig,
		NowUnix:     now,
	}

	data, audit, err := gw.HandleExport(req)
	if err != nil || string(data) != "id,amt\n1,500\n" {
		t.Fatalf("HandleExport valid = (%q, %v)", data, err)
	}
	if strings.Contains(audit, string(secret)) || strings.Contains(audit, sig) {
		t.Fatalf("HandleExport leaked secret/sig into audit log: %q", audit)
	}

	// Second call must be blocked as replay.
	_, auditReplay, err := gw.HandleExport(req)
	if !errors.Is(err, ErrReplayDetected) {
		t.Fatalf("HandleExport replay = %v, want ErrReplayDetected", err)
	}
	if strings.Contains(auditReplay, string(secret)) || strings.Contains(auditReplay, sig) {
		t.Fatalf("HandleExport replay leaked secret/sig: %q", auditReplay)
	}
}
