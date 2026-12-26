package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// RequestPromotion is the realized Promotion view attached to an Access request.
type RequestPromotion struct {
	PromotionID     string     `json:"promotionId"`
	Status          string     `json:"status"`
	StartedAt       time.Time  `json:"startedAt"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	EndedAt         *time.Time `json:"endedAt,omitempty"`
	EndReason       string     `json:"endReason,omitempty"`
	DemotionPending *bool      `json:"demotionPending,omitempty"`
}

// RequestSummary is one Access request in GET /api/v1/cli/requests.
type RequestSummary struct {
	AccessRequestID   string            `json:"accessRequestId"`
	RequesterEmail    string            `json:"requesterEmail"`
	PromotedEmail     string            `json:"promotedEmail"`
	AccountID         string            `json:"accountId"`
	AccountName       string            `json:"accountName"`
	PermissionSetARN  string            `json:"permissionSetArn"`
	PermissionSetName string            `json:"permissionSetName"`
	RequestedAt       time.Time         `json:"requestedAt"`
	DurationSeconds   int               `json:"durationSeconds"`
	Reason            string            `json:"reason"`
	State             string            `json:"state"`
	Outcome           string            `json:"outcome,omitempty"`
	ReasonCode        string            `json:"reasonCode,omitempty"`
	DisplayState      string            `json:"displayState"`
	Promotion         *RequestPromotion `json:"promotion"`
}

// RequestDetail is one Access request from GET /api/v1/cli/requests/{accessRequestId}.
type RequestDetail struct {
	RequestSummary
	RequesterDisplayName string     `json:"requesterDisplayName,omitempty"`
	Cause                string     `json:"cause,omitempty"`
	RuleID               string     `json:"ruleId,omitempty"`
	ApprovalID           string     `json:"approvalId,omitempty"`
	PromotionID          string     `json:"promotionId,omitempty"`
	UpdatedAt            time.Time  `json:"updatedAt"`
	ResolvedAt           *time.Time `json:"resolvedAt,omitempty"`
}

// RequestsPage is one newest-first page of the caller's Access requests.
type RequestsPage struct {
	Items      []RequestSummary `json:"items"`
	NextCursor *string          `json:"nextCursor"`
}

// ListRequestsOptions are the optional filters and keyset pagination parameters for ListRequests.
type ListRequestsOptions struct {
	Status string
	Limit  int
	Cursor string
}

// ListRequests lists the authenticated caller's own Access requests, newest first.
func (c *Client) ListRequests(ctx context.Context, opts ListRequestsOptions) (*RequestsPage, error) {
	query := url.Values{}
	if status := strings.TrimSpace(opts.Status); status != "" {
		query.Set("status", status)
	}
	if opts.Limit > 0 {
		query.Set("limit", strconv.Itoa(opts.Limit))
	}
	if cursor := strings.TrimSpace(opts.Cursor); cursor != "" {
		query.Set("cursor", cursor)
	}
	path := "/requests"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var page RequestsPage
	if err := c.Do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// GetRequest fetches one of the caller's Access requests. When waitSeconds is positive
// the server holds the read for up to that bounded wait (capped at 20s server-side).
func (c *Client) GetRequest(ctx context.Context, accessRequestID string, waitSeconds int) (*RequestDetail, error) {
	if strings.TrimSpace(accessRequestID) == "" {
		return nil, errors.New("access request id is required")
	}
	path := "/requests/" + url.PathEscape(accessRequestID)
	if waitSeconds > 0 {
		path += "?waitSeconds=" + strconv.Itoa(waitSeconds)
	}
	var detail RequestDetail
	if err := c.Do(ctx, http.MethodGet, path, nil, &detail); err != nil {
		return nil, err
	}
	if detail.AccessRequestID == "" {
		return nil, fmt.Errorf("invalid access request response: missing accessRequestId")
	}
	return &detail, nil
}
