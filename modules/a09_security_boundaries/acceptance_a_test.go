package a09security

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestAcceptanceA_AuthorizeOrderAccess(t *testing.T) {
	t.Parallel()

	orderT1 := OrderResource{OrderID: "ord-1001", TenantID: "tenant-alpha"}
	orderT2 := OrderResource{OrderID: "ord-2002", TenantID: "tenant-beta"}

	cases := []struct {
		name     string
		actor    Principal
		resource OrderResource
		action   Action
		wantErr  error
	}{
		{
			name:     "unauthenticated principal rejected",
			actor:    Principal{Subject: "u1", TenantID: "tenant-alpha", Role: "admin", Authenticated: false},
			resource: orderT1,
			action:   ActionRead,
			wantErr:  ErrUnauthenticated,
		},
		{
			name:     "blank subject rejected",
			actor:    Principal{Subject: "", TenantID: "tenant-alpha", Role: "admin", Authenticated: true},
			resource: orderT1,
			action:   ActionRead,
			wantErr:  ErrUnauthenticated,
		},
		{
			name:     "blank actor tenant rejected",
			actor:    Principal{Subject: "u1", TenantID: "", Role: "admin", Authenticated: true},
			resource: orderT1,
			action:   ActionRead,
			wantErr:  ErrUnauthenticated,
		},
		{
			name:     "blank resource tenant rejected as cross-tenant",
			actor:    Principal{Subject: "u1", TenantID: "tenant-alpha", Role: "admin", Authenticated: true},
			resource: OrderResource{OrderID: "ord-orphan", TenantID: ""},
			action:   ActionRead,
			wantErr:  ErrCrossTenantDenied,
		},
		{
			name:     "viewer cross-tenant denied",
			actor:    Principal{Subject: "v1", TenantID: "tenant-alpha", Role: "viewer", Authenticated: true},
			resource: orderT2,
			action:   ActionRead,
			wantErr:  ErrCrossTenantDenied,
		},
		{
			name:     "admin cross-tenant denied (no admin IDOR bypass)",
			actor:    Principal{Subject: "a1", TenantID: "tenant-alpha", Role: "admin", Authenticated: true},
			resource: orderT2,
			action:   ActionExport,
			wantErr:  ErrCrossTenantDenied,
		},
		{
			name:     "viewer allowed read",
			actor:    Principal{Subject: "v1", TenantID: "tenant-alpha", Role: "viewer", Authenticated: true},
			resource: orderT1,
			action:   ActionRead,
			wantErr:  nil,
		},
		{
			name:     "viewer denied cancel",
			actor:    Principal{Subject: "v1", TenantID: "tenant-alpha", Role: "viewer", Authenticated: true},
			resource: orderT1,
			action:   ActionCancel,
			wantErr:  ErrForbiddenAction,
		},
		{
			name:     "viewer denied export",
			actor:    Principal{Subject: "v1", TenantID: "tenant-alpha", Role: "viewer", Authenticated: true},
			resource: orderT1,
			action:   ActionExport,
			wantErr:  ErrForbiddenAction,
		},
		{
			name:     "operator allowed read",
			actor:    Principal{Subject: "op1", TenantID: "tenant-alpha", Role: "operator", Authenticated: true},
			resource: orderT1,
			action:   ActionRead,
			wantErr:  nil,
		},
		{
			name:     "operator allowed cancel",
			actor:    Principal{Subject: "op1", TenantID: "tenant-alpha", Role: "operator", Authenticated: true},
			resource: orderT1,
			action:   ActionCancel,
			wantErr:  nil,
		},
		{
			name:     "operator denied export",
			actor:    Principal{Subject: "op1", TenantID: "tenant-alpha", Role: "operator", Authenticated: true},
			resource: orderT1,
			action:   ActionExport,
			wantErr:  ErrForbiddenAction,
		},
		{
			name:     "admin allowed read cancel export on own tenant",
			actor:    Principal{Subject: "a1", TenantID: "tenant-alpha", Role: "admin", Authenticated: true},
			resource: orderT1,
			action:   ActionExport,
			wantErr:  nil,
		},
		{
			name:     "unknown role default-denied",
			actor:    Principal{Subject: "s1", TenantID: "tenant-alpha", Role: "superadmin", Authenticated: true},
			resource: orderT1,
			action:   ActionRead,
			wantErr:  ErrForbiddenAction,
		},
		{
			name:     "unknown action default-denied even for admin",
			actor:    Principal{Subject: "a1", TenantID: "tenant-alpha", Role: "admin", Authenticated: true},
			resource: orderT1,
			action:   Action("delete"),
			wantErr:  ErrForbiddenAction,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := AuthorizeOrderAccess(tc.actor, tc.resource, tc.action)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("AuthorizeOrderAccess() error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestAcceptanceA_SignAndVerifyWebhook(t *testing.T) {
	t.Parallel()

	secret := []byte("whsec_orderpulse_test_9911")
	body := []byte(`{"event":"order.exported","order_id":"ord-42"}`)
	ts := int64(1700000100)
	now := int64(1700000120)
	maxSkew := int64(300)

	sig := SignWebhook(secret, ts, body)
	if len(sig) != 64 || sig != strings.ToLower(sig) {
		t.Fatalf("SignWebhook() = %q, want 64-char lowercase hex HMAC-SHA256", sig)
	}

	// Valid verification without replay cache.
	if err := VerifyWebhook(secret, ts, body, sig, now, maxSkew, nil); err != nil {
		t.Fatalf("VerifyWebhook(valid, nil cache) unexpected error: %v", err)
	}

	// Exact skew boundaries (past and future) must succeed.
	if err := VerifyWebhook(secret, now-maxSkew, body, SignWebhook(secret, now-maxSkew, body), now, maxSkew, nil); err != nil {
		t.Fatalf("VerifyWebhook(exact past boundary) failed: %v", err)
	}
	if err := VerifyWebhook(secret, now+maxSkew, body, SignWebhook(secret, now+maxSkew, body), now, maxSkew, nil); err != nil {
		t.Fatalf("VerifyWebhook(exact future boundary) failed: %v", err)
	}

	// Past skew violation.
	staleTS := now - maxSkew - 1
	staleSig := SignWebhook(secret, staleTS, body)
	if err := VerifyWebhook(secret, staleTS, body, staleSig, now, maxSkew, nil); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("VerifyWebhook(stale) = %v, want ErrTimestampSkew", err)
	}

	// Future skew violation.
	futureTS := now + maxSkew + 1
	futureSig := SignWebhook(secret, futureTS, body)
	if err := VerifyWebhook(secret, futureTS, body, futureSig, now, maxSkew, nil); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("VerifyWebhook(future) = %v, want ErrTimestampSkew", err)
	}

	// Tampered body, wrong secret, blank secret, blank sig, malformed hex.
	if err := VerifyWebhook(secret, ts, []byte(`{"tampered":true}`), sig, now, maxSkew, nil); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyWebhook(tampered body) = %v, want ErrInvalidSignature", err)
	}
	if err := VerifyWebhook([]byte("wrong-secret"), ts, body, sig, now, maxSkew, nil); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyWebhook(wrong secret) = %v, want ErrInvalidSignature", err)
	}
	if err := VerifyWebhook(nil, ts, body, sig, now, maxSkew, nil); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyWebhook(empty secret) = %v, want ErrInvalidSignature", err)
	}
	if err := VerifyWebhook(secret, ts, body, "", now, maxSkew, nil); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyWebhook(empty sig) = %v, want ErrInvalidSignature", err)
	}
	if err := VerifyWebhook(secret, ts, body, "not-valid-hex!!!", now, maxSkew, nil); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyWebhook(non-hex sig) = %v, want ErrInvalidSignature", err)
	}

	// Replay protection + case-insensitive hex normalization + non-poisoning on invalid sig.
	cache := NewReplayCache()
	badSig := strings.Repeat("a", 64)
	if err := VerifyWebhook(secret, ts, body, badSig, now, maxSkew, cache); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyWebhook(bad sig with cache) = %v, want ErrInvalidSignature", err)
	}
	if err := VerifyWebhook(secret, ts, body, sig, now, maxSkew, cache); err != nil {
		t.Fatalf("VerifyWebhook(first valid delivery) failed: %v", err)
	}
	if err := VerifyWebhook(secret, ts, body, sig, now+5, maxSkew, cache); !errors.Is(err, ErrReplayDetected) {
		t.Fatalf("VerifyWebhook(replayed exact sig) = %v, want ErrReplayDetected", err)
	}
	if err := VerifyWebhook(secret, ts, body, strings.ToUpper(sig), now+5, maxSkew, cache); !errors.Is(err, ErrReplayDetected) {
		t.Fatalf("VerifyWebhook(replayed uppercase sig) = %v, want ErrReplayDetected", err)
	}

	// Concurrent replay test: exactly one goroutine succeeds.
	concCache := NewReplayCache()
	concTS := now + 10
	concSig := SignWebhook(secret, concTS, body)
	var okCount, replayCount atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			err := VerifyWebhook(secret, concTS, body, concSig, now+10, maxSkew, concCache)
			switch {
			case err == nil:
				okCount.Add(1)
			case errors.Is(err, ErrReplayDetected):
				replayCount.Add(1)
			default:
				t.Errorf("unexpected concurrent VerifyWebhook error: %v", err)
			}
		})
	}
	wg.Wait()
	if okCount.Load() != 1 || replayCount.Load() != 15 {
		t.Fatalf("concurrent VerifyWebhook: ok=%d replay=%d, want ok=1 replay=15", okCount.Load(), replayCount.Load())
	}
}

func TestAcceptanceA_ReadExportArtifact(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "exports")
	nestedDir := filepath.Join(rootDir, "tenant-alpha", "2026")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	outsideFile := filepath.Join(tmp, "outside_secret.txt")
	if err := os.WriteFile(outsideFile, []byte("DO_NOT_EXFILTRATE"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}

	payload := []byte("order_id,amount_cents\nord-1,1999\n")
	if err := os.WriteFile(filepath.Join(nestedDir, "orders.csv"), payload, 0o600); err != nil {
		t.Fatalf("write orders.csv: %v", err)
	}

	// Exact size boundary succeeds.
	got, err := ReadExportArtifact(rootDir, "tenant-alpha/2026/orders.csv", int64(len(payload)))
	if err != nil {
		t.Fatalf("ReadExportArtifact(exact limit) failed: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("ReadExportArtifact() = %q, want %q", got, payload)
	}

	// Oversized artifact rejected.
	if _, err := ReadExportArtifact(rootDir, "tenant-alpha/2026/orders.csv", int64(len(payload)-1)); !errors.Is(err, ErrArtifactTooLarge) {
		t.Fatalf("ReadExportArtifact(oversized) = %v, want ErrArtifactTooLarge", err)
	}

	// Non-positive maxBytes rejected.
	if _, err := ReadExportArtifact(rootDir, "tenant-alpha/2026/orders.csv", 0); !errors.Is(err, ErrArtifactTooLarge) {
		t.Fatalf("ReadExportArtifact(maxBytes=0) = %v, want ErrArtifactTooLarge", err)
	}

	// Traversal attempts rejected with ErrPathTraversal.
	badPaths := []string{
		"",
		"../outside_secret.txt",
		"tenant-alpha/../../outside_secret.txt",
		outsideFile,
	}
	for _, p := range badPaths {
		if _, err := ReadExportArtifact(rootDir, p, 4096); !errors.Is(err, ErrPathTraversal) {
			t.Fatalf("ReadExportArtifact(%q) = %v, want ErrPathTraversal", p, err)
		}
	}

	// Missing file inside root returns os.ErrNotExist.
	if _, err := ReadExportArtifact(rootDir, "tenant-alpha/2026/missing.csv", 4096); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadExportArtifact(missing) = %v, want os.ErrNotExist", err)
	}
}
