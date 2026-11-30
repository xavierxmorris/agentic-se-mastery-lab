package a08architecture

import (
	"errors"
	"strings"
	"time"
)

// Clock is a hexagonal port supplying deterministic timestamps to the domain core.
type Clock interface {
	Now() time.Time
}

// PolicyPort is a hexagonal port returning tenant auto-approval monetary limits.
type PolicyPort interface {
	MaxAutoApproveCents(tenantID string) (int64, error)
}

// AuditSink is a hexagonal port recording every approval decision durably.
type AuditSink interface {
	Record(entry AuditEntry) error
}

// AuditEntry records an order approval decision for compliance and replay.
type AuditEntry struct {
	OrderID  string
	TenantID string
	Decision string
	At       time.Time
}

// ApprovalRequest captures the domain inputs required to evaluate an order.
type ApprovalRequest struct {
	OrderID     string
	TenantID    string
	AmountCents int64
	RiskScore   int
}

// ApprovalDecision captures the outcome and deterministic decision timestamp.
type ApprovalDecision struct {
	Approved  bool
	Reason    string
	DecidedAt time.Time
}

// OrderApprovalService evaluates orders strictly through injected hexagonal ports.
type OrderApprovalService struct {
	clock  Clock
	policy PolicyPort
	audit  AuditSink
}

// NewOrderApprovalService constructs an OrderApprovalService wired with its ports.
func NewOrderApprovalService(clock Clock, policy PolicyPort, audit AuditSink) *OrderApprovalService {
	return &OrderApprovalService{
		clock:  clock,
		policy: policy,
		audit:  audit,
	}
}

// Evaluate validates req, queries PolicyPort for the tenant limit, timestamps
// the decision via Clock, records it in AuditSink, and propagates all errors.
func (s *OrderApprovalService) Evaluate(req ApprovalRequest) (ApprovalDecision, error) {
	if err := s.validatePorts(); err != nil {
		return ApprovalDecision{}, err
	}
	if err := validateApprovalRequest(req); err != nil {
		return ApprovalDecision{}, err
	}

	maxCents, err := s.policy.MaxAutoApproveCents(req.TenantID)
	if err != nil {
		return ApprovalDecision{}, err
	}

	now := s.clock.Now()
	decision := decideApproval(req, maxCents, now)

	if err := s.audit.Record(AuditEntry{
		OrderID:  req.OrderID,
		TenantID: req.TenantID,
		Decision: decision.Reason,
		At:       now,
	}); err != nil {
		return ApprovalDecision{}, err
	}

	return decision, nil
}

func (s *OrderApprovalService) validatePorts() error {
	if s == nil || s.clock == nil || s.policy == nil || s.audit == nil {
		return errors.New("order approval service requires clock, policy, and audit ports")
	}
	return nil
}

func validateApprovalRequest(req ApprovalRequest) error {
	if strings.TrimSpace(req.OrderID) == "" {
		return errors.New("order_id must not be blank")
	}
	if strings.TrimSpace(req.TenantID) == "" {
		return errors.New("tenant_id must not be blank")
	}
	if req.AmountCents < 0 {
		return errors.New("amount_cents must be non-negative")
	}
	return nil
}

func decideApproval(req ApprovalRequest, maxCents int64, now time.Time) ApprovalDecision {
	if req.RiskScore >= 80 {
		return ApprovalDecision{Approved: false, Reason: "high_risk", DecidedAt: now}
	}
	if req.AmountCents > maxCents {
		return ApprovalDecision{Approved: false, Reason: "exceeds_limit", DecidedAt: now}
	}
	return ApprovalDecision{Approved: true, Reason: "auto_approved", DecidedAt: now}
}
