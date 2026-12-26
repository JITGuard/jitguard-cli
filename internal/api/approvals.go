package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Approval is one pending Approval request where the caller is an approver.
type Approval struct {
	ApprovalID string `json:"approvalId"`
	AccountPermissionSet
	RequesterEmail       string `json:"requesterEmail"`
	RequesterDisplayName string `json:"requesterDisplayName,omitempty"`
	Reason               string `json:"reason"`
	RequestedAt          string `json:"requestedAt"`
	ExpiresAt            string `json:"expiresAt,omitempty"`
	DurationSeconds      int    `json:"durationSeconds"`
}

// ApprovalsResponse is the pending approvals payload from GET /approvals.
type ApprovalsResponse struct {
	Approvals []Approval `json:"approvals"`
}

// ListApprovals lists pending Approval requests where the caller is an approver.
func (c *Client) ListApprovals(ctx context.Context) ([]Approval, error) {
	var response ApprovalsResponse
	if err := c.Do(ctx, http.MethodGet, "/approvals", nil, &response); err != nil {
		return nil, err
	}
	if response.Approvals == nil {
		return []Approval{}, nil
	}
	return response.Approvals, nil
}

// ApprovalDecision is the decision submitted for a pending Approval.
type ApprovalDecision string

const (
	ApprovalDecisionApproved ApprovalDecision = "approved"
	ApprovalDecisionDenied   ApprovalDecision = "denied"
)

// Valid reports whether the decision is approved or denied.
func (d ApprovalDecision) Valid() bool {
	return d == ApprovalDecisionApproved || d == ApprovalDecisionDenied
}

type approvalDecisionRequest struct {
	Decision ApprovalDecision `json:"decision"`
}

// DecideApproval submits an approved or denied decision for a pending Approval.
func (c *Client) DecideApproval(ctx context.Context, approvalID string, decision ApprovalDecision, idempotencyKey string) (*ActionAcceptedResponse, error) {
	approvalID = strings.TrimSpace(approvalID)
	if approvalID == "" {
		return nil, errors.New("approval id is required")
	}
	if !decision.Valid() {
		return nil, errors.New("decision must be approved or denied")
	}
	var response ActionAcceptedResponse
	path := "/approvals/" + url.PathEscape(approvalID) + "/decision"
	if err := c.doIdempotentAction(ctx, path, approvalDecisionRequest{Decision: decision}, &response, idempotencyKey); err != nil {
		return nil, err
	}
	if err := validateActionAccepted(&response); err != nil {
		return nil, err
	}
	return &response, nil
}
