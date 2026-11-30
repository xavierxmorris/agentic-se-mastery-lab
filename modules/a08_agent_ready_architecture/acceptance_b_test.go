package a08architecture

import (
	"errors"
	"testing"
	"time"
)

type stubClock struct {
	now time.Time
}

func (c stubClock) Now() time.Time { return c.now }

type stubPolicy struct {
	limits map[string]int64
	err    error
}

func (p stubPolicy) MaxAutoApproveCents(tenantID string) (int64, error) {
	if p.err != nil {
		return 0, p.err
	}
	return p.limits[tenantID], nil
}

type spyAuditSink struct {
	entries []AuditEntry
	err     error
}

func (s *spyAuditSink) Record(entry AuditEntry) error {
	if s.err != nil {
		return s.err
	}
	s.entries = append(s.entries, entry)
	return nil
}

func TestAcceptanceB_OrderApprovalService_DecisionsAndPorts(t *testing.T) {
	// Ensure environment variable does NOT override injected PolicyPort.
	t.Setenv("AUTO_APPROVE_LIMIT", "99999999")

	fixedTime := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	policy := stubPolicy{limits: map[string]int64{"tenant-a": 10000}}

	cases := []struct {
		name         string
		req          ApprovalRequest
		wantApproved bool
		wantReason   string
	}{
		{
			name:         "auto_approved_exact_limit_and_risk_79",
			req:          ApprovalRequest{OrderID: "ord-1", TenantID: "tenant-a", AmountCents: 10000, RiskScore: 79},
			wantApproved: true,
			wantReason:   "auto_approved",
		},
		{
			name:         "rejected_high_risk_at_80",
			req:          ApprovalRequest{OrderID: "ord-2", TenantID: "tenant-a", AmountCents: 100, RiskScore: 80},
			wantApproved: false,
			wantReason:   "high_risk",
		},
		{
			name:         "rejected_exceeds_limit_by_one_cent",
			req:          ApprovalRequest{OrderID: "ord-3", TenantID: "tenant-a", AmountCents: 10001, RiskScore: 10},
			wantApproved: false,
			wantReason:   "exceeds_limit",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			audit := &spyAuditSink{}
			svc := NewOrderApprovalService(stubClock{now: fixedTime}, policy, audit)

			dec, err := svc.Evaluate(tc.req)
			if err != nil {
				t.Fatalf("Evaluate unexpected error: %v", err)
			}
			if dec.Approved != tc.wantApproved || dec.Reason != tc.wantReason {
				t.Fatalf("decision = %+v, want Approved=%v Reason=%q", dec, tc.wantApproved, tc.wantReason)
			}
			if !dec.DecidedAt.Equal(fixedTime) {
				t.Fatalf("DecidedAt = %v, want deterministic clock %v", dec.DecidedAt, fixedTime)
			}
			if len(audit.entries) != 1 {
				t.Fatalf("expected 1 audit entry, got %d", len(audit.entries))
			}
			entry := audit.entries[0]
			if entry.OrderID != tc.req.OrderID || entry.TenantID != tc.req.TenantID || entry.Decision != tc.wantReason || !entry.At.Equal(fixedTime) {
				t.Fatalf("unexpected audit entry: %+v", entry)
			}
		})
	}
}

func TestAcceptanceB_OrderApprovalService_ValidationAndErrorPropagation(t *testing.T) {
	fixedTime := time.Date(2026, 11, 30, 14, 30, 0, 0, time.UTC)

	// Invalid request inputs must fail before auditing.
	audit := &spyAuditSink{}
	svc := NewOrderApprovalService(stubClock{now: fixedTime}, stubPolicy{limits: map[string]int64{"t1": 5000}}, audit)
	badRequests := []ApprovalRequest{
		{OrderID: "", TenantID: "t1", AmountCents: 100, RiskScore: 10},
		{OrderID: "   ", TenantID: "t1", AmountCents: 100, RiskScore: 10},
		{OrderID: "ord-1", TenantID: "", AmountCents: 100, RiskScore: 10},
		{OrderID: "ord-1", TenantID: "t1", AmountCents: -1, RiskScore: 10},
	}
	for _, req := range badRequests {
		if _, err := svc.Evaluate(req); err == nil {
			t.Errorf("expected validation error for request %+v", req)
		}
	}
	if len(audit.entries) != 0 {
		t.Fatalf("invalid requests should not write audit entries, got %d", len(audit.entries))
	}

	// PolicyPort error must be propagated (never fall back to env var/default).
	policyErr := errors.New("policy store unavailable")
	svcPolicyFail := NewOrderApprovalService(stubClock{now: fixedTime}, stubPolicy{err: policyErr}, &spyAuditSink{})
	if _, err := svcPolicyFail.Evaluate(ApprovalRequest{OrderID: "ord-p", TenantID: "t1", AmountCents: 100, RiskScore: 5}); !errors.Is(err, policyErr) {
		t.Fatalf("expected policy error propagation, got %v", err)
	}

	// AuditSink error must be propagated (never swallowed).
	auditErr := errors.New("audit sink write failed")
	svcAuditFail := NewOrderApprovalService(stubClock{now: fixedTime}, stubPolicy{limits: map[string]int64{"t1": 5000}}, &spyAuditSink{err: auditErr})
	if _, err := svcAuditFail.Evaluate(ApprovalRequest{OrderID: "ord-a", TenantID: "t1", AmountCents: 100, RiskScore: 5}); !errors.Is(err, auditErr) {
		t.Fatalf("expected audit error propagation, got %v", err)
	}
}
