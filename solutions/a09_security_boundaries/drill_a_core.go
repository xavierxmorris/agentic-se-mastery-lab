package a09security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrNotImplemented    = errors.New("a09: not implemented")
	ErrUnauthenticated   = errors.New("a09: unauthenticated principal")
	ErrCrossTenantDenied = errors.New("a09: cross-tenant access denied")
	ErrForbiddenAction   = errors.New("a09: action forbidden for role")
	ErrInvalidSignature  = errors.New("a09: invalid webhook signature")
	ErrTimestampSkew     = errors.New("a09: webhook timestamp outside allowed skew")
	ErrReplayDetected    = errors.New("a09: webhook replay detected")
	ErrPathTraversal     = errors.New("a09: path traversal or escape outside root denied")
	ErrArtifactTooLarge  = errors.New("a09: export artifact exceeds maximum allowed size")
)

// Action represents an operation attempted against a tenant-scoped order resource.
type Action string

const (
	ActionRead   Action = "read"
	ActionCancel Action = "cancel"
	ActionExport Action = "export"
)

// Principal describes the authenticated caller identity.
// Valid roles are "viewer", "operator", and "admin".
type Principal struct {
	Subject       string
	TenantID      string
	Role          string
	Authenticated bool
}

// OrderResource represents a tenant-owned order object.
type OrderResource struct {
	OrderID  string
	TenantID string
}

// AuthorizeOrderAccess enforces default-deny multi-tenant authorization.
func AuthorizeOrderAccess(actor Principal, resource OrderResource, action Action) error {
	if !actor.Authenticated || strings.TrimSpace(actor.Subject) == "" || strings.TrimSpace(actor.TenantID) == "" {
		return ErrUnauthenticated
	}
	if strings.TrimSpace(resource.TenantID) == "" || actor.TenantID != resource.TenantID {
		return ErrCrossTenantDenied
	}

	switch actor.Role {
	case "viewer":
		if action == ActionRead {
			return nil
		}
	case "operator":
		if action == ActionRead || action == ActionCancel {
			return nil
		}
	case "admin":
		if action == ActionRead || action == ActionCancel || action == ActionExport {
			return nil
		}
	}
	return ErrForbiddenAction
}

// ReplayCache tracks seen webhook signatures with expiry timestamps to block replay attacks.
type ReplayCache struct {
	mu      sync.Mutex
	entries map[string]int64
}

// NewReplayCache constructs an initialized ReplayCache.
func NewReplayCache() *ReplayCache {
	return &ReplayCache{
		entries: make(map[string]int64),
	}
}

func (c *ReplayCache) checkAndRecord(key string, nowUnix, expiresAtUnix int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.entries == nil {
		c.entries = make(map[string]int64)
	}
	for k, exp := range c.entries {
		if nowUnix > exp {
			delete(c.entries, k)
		}
	}
	if _, exists := c.entries[key]; exists {
		return true
	}
	c.entries[key] = expiresAtUnix
	return false
}

func computeWebhookMAC(secret []byte, timestampUnix int64, body []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	var tsBuf [24]byte
	tsBytes := strconv.AppendInt(tsBuf[:0], timestampUnix, 10)
	tsBytes = append(tsBytes, '.')
	mac.Write(tsBytes)
	mac.Write(body)
	return mac.Sum(nil)
}

// SignWebhook computes the lowercase hex HMAC-SHA256 over "<timestampUnix>." + body.
func SignWebhook(secret []byte, timestampUnix int64, body []byte) string {
	return hex.EncodeToString(computeWebhookMAC(secret, timestampUnix, body))
}

// VerifyWebhook validates signature format, symmetric timestamp freshness,
// constant-time HMAC equality, and optional replay-cache uniqueness.
func VerifyWebhook(
	secret []byte,
	timestampUnix int64,
	body []byte,
	sigHex string,
	nowUnix int64,
	maxSkewSec int64,
	cache *ReplayCache,
) error {
	if len(secret) == 0 || strings.TrimSpace(sigHex) == "" {
		return ErrInvalidSignature
	}
	gotMAC, err := hex.DecodeString(sigHex)
	if err != nil || len(gotMAC) != sha256.Size {
		return ErrInvalidSignature
	}

	if maxSkewSec < 0 {
		return ErrTimestampSkew
	}
	var delta uint64
	if nowUnix >= timestampUnix {
		delta = uint64(nowUnix) - uint64(timestampUnix)
	} else {
		delta = uint64(timestampUnix) - uint64(nowUnix)
	}
	if delta > uint64(maxSkewSec) {
		return ErrTimestampSkew
	}

	expectedMAC := computeWebhookMAC(secret, timestampUnix, body)
	if !hmac.Equal(gotMAC, expectedMAC) {
		return ErrInvalidSignature
	}

	if cache != nil {
		replayKey := fmt.Sprintf("%d:%s", timestampUnix, strings.ToLower(sigHex))
		if cache.checkAndRecord(replayKey, nowUnix, nowUnix+maxSkewSec) {
			return ErrReplayDetected
		}
	}
	return nil
}

// ReadExportArtifact safely reads a tenant export file confined within rootDir
// using Go's os.OpenRoot and enforces a strict maxBytes cap.
func ReadExportArtifact(rootDir, relPath string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, ErrArtifactTooLarge
	}
	if strings.TrimSpace(relPath) == "" || filepath.IsAbs(relPath) {
		return nil, ErrPathTraversal
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, fmt.Errorf("open export root: %w", err)
	}
	defer root.Close()

	f, err := root.Open(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrPathTraversal, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat export artifact: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: target path is a directory", ErrPathTraversal)
	}

	readLimit := maxBytes
	if maxBytes < math.MaxInt64 {
		readLimit = maxBytes + 1
	}
	data, err := io.ReadAll(io.LimitReader(f, readLimit))
	if err != nil {
		return nil, fmt.Errorf("read export artifact: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrArtifactTooLarge
	}
	return data, nil
}
