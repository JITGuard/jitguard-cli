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

// RequestOption is one eligible account/permission-set pair returned by GET /request-options.
type RequestOption struct {
	AccountID          string `json:"accountId"`
	AccountName        string `json:"accountName"`
	PermissionSetARN   string `json:"permissionSetArn"`
	PermissionSetName  string `json:"permissionSetName"`
	MaxDurationSeconds int    `json:"maxDurationSeconds"`
	ReasonRequired     bool   `json:"reasonRequired"`
}

// RequestOptionsResponse is the JSON body of GET /request-options.
type RequestOptionsResponse struct {
	Options []RequestOption `json:"options"`
}

// CreateRequestInput is the strict POST /requests body.
type CreateRequestInput struct {
	AccountID        string `json:"accountId"`
	PermissionSetARN string `json:"permissionSetArn"`
	DurationSeconds  int    `json:"durationSeconds"`
	Reason           string `json:"reason,omitempty"`
}

// CreateRequestResponse is the 202 response of POST /requests.
type CreateRequestResponse struct {
	AccessRequestID string `json:"accessRequestId"`
	State           string `json:"state"`
}

// RequestPromotion is the realized Promotion attached to an Access request.
type RequestPromotion struct {
	PromotionID     string     `json:"promotionId"`
	Status          string     `json:"status"`
	StartedAt       time.Time  `json:"startedAt"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	EndedAt         *time.Time `json:"endedAt,omitempty"`
	EndReason       string     `json:"endReason,omitempty"`
	DemotionPending *bool      `json:"demotionPending,omitempty"`
}

// RequestSummary is one Access request row from GET /requests.
type RequestSummary struct {
	AccessRequestID   string              `json:"accessRequestId"`
	RequesterEmail    string              `json:"requesterEmail"`
	PromotedEmail     string              `json:"promotedEmail"`
	AccountID         string              `json:"accountId"`
	AccountName       string              `json:"accountName"`
	PermissionSetARN  string              `json:"permissionSetArn"`
	PermissionSetName string              `json:"permissionSetName"`
	RequestedAt       time.Time           `json:"requestedAt"`
	DurationSeconds   int                 `json:"durationSeconds"`
	Reason            string              `json:"reason"`
	State             string              `json:"state"`
	Outcome           string              `json:"outcome,omitempty"`
	ReasonCode        string              `json:"reasonCode,omitempty"`
	DisplayState      RequestDisplayState `json:"displayState"`
	Promotion         *RequestPromotion   `json:"promotion"`
}

// RequestDetail is the lifecycle detail returned by GET /requests/{accessRequestId}.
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

// RequestsPage is one page from GET /requests.
type RequestsPage struct {
	Items      []RequestSummary `json:"items"`
	NextCursor *string          `json:"nextCursor"`
}

// RequestOptions fetches the caller's eligible account and permission-set pairs.
func (c *Client) RequestOptions(ctx context.Context) (*RequestOptionsResponse, error) {
	var response RequestOptionsResponse
	if err := c.Do(ctx, http.MethodGet, "/request-options", nil, &response); err != nil {
		return nil, err
	}
	if response.Options == nil {
		response.Options = []RequestOption{}
	}
	return &response, nil
}

// SubmitRequest sends payload as the exact request body with key as the Idempotency-Key header.
func (c *Client) SubmitRequest(ctx context.Context, key string, payload []byte) (*CreateRequestResponse, error) {
	if strings.TrimSpace(key) == "" {
		return nil, errors.New("idempotency key is required")
	}
	if len(key) > 256 {
		return nil, fmt.Errorf("idempotency key is %d characters; maximum is 256", len(key))
	}
	var response CreateRequestResponse
	if err := c.doPayload(ctx, http.MethodPost, "/requests", payload, &response, requestOptions{
		authenticated: true,
		headers:       map[string]string{"Idempotency-Key": key},
	}); err != nil {
		return nil, err
	}
	if strings.TrimSpace(response.AccessRequestID) == "" {
		return nil, errors.New("invalid create request response: missing accessRequestId")
	}
	if response.State == "" {
		return nil, errors.New("invalid create request response: missing state")
	}
	return &response, nil
}

// GetRequest reads one owned Access request, optionally with a bounded waitSeconds.
func (c *Client) GetRequest(ctx context.Context, accessRequestID string, waitSeconds int) (*RequestDetail, error) {
	if strings.TrimSpace(accessRequestID) == "" {
		return nil, errors.New("access request id is required")
	}
	path := "/requests/" + url.PathEscape(accessRequestID)
	if waitSeconds > 0 {
		query := url.Values{}
		query.Set("waitSeconds", strconv.Itoa(waitSeconds))
		path += "?" + query.Encode()
	}
	var detail RequestDetail
	if err := c.Do(ctx, http.MethodGet, path, nil, &detail); err != nil {
		return nil, err
	}
	if strings.TrimSpace(detail.AccessRequestID) == "" {
		return nil, errors.New("invalid request detail response: missing accessRequestId")
	}
	return &detail, nil
}

// ListRequests lists the caller's own Access requests filtered by status.
func (c *Client) ListRequests(ctx context.Context, status string, limit int) (*RequestsPage, error) {
	query := url.Values{}
	if status != "" {
		query.Set("status", status)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	path := "/requests"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var page RequestsPage
	if err := c.Do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return nil, err
	}
	if page.Items == nil {
		page.Items = []RequestSummary{}
	}
	return &page, nil
}
