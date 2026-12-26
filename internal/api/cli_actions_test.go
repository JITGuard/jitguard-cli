package api_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

type capturedRequest struct {
	Method         string
	Path           string
	EscapedPath    string
	Query          string
	IdempotencyKey string
	Authorization  string
	Body           string
	ContentType    string
}

type actionRequestCapture struct {
	mu       sync.Mutex
	requests []capturedRequest
}

func (c *actionRequestCapture) capture(r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, capturedRequest{
		Method:         r.Method,
		Path:           r.URL.Path,
		EscapedPath:    r.URL.EscapedPath(),
		Query:          r.URL.RawQuery,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
		Authorization:  r.Header.Get("Authorization"),
		Body:           string(body),
		ContentType:    r.Header.Get("Content-Type"),
	})
}

func (c *actionRequestCapture) snapshot() []capturedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capturedRequest(nil), c.requests...)
}

func newActionTestClient(t *testing.T, serverURL string) *api.Client {
	t.Helper()
	client, err := api.NewClient(api.Options{Endpoint: serverURL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "test-access-token"})
	return client
}

func acceptedResponse() api.ActionAcceptedResponse {
	return api.ActionAcceptedResponse{State: "accepted"}
}

func requestSummary(promotionID, accountName, permissionSetName, status, expiresAt string) api.RequestSummary {
	return api.RequestSummary{
		AccessRequestID: "AR#" + promotionID,
		RequesterEmail:  "ada@example.com",
		PromotedEmail:   "ada@example.com",
		AccountPermissionSet: api.AccountPermissionSet{
			AccountID:         "267047063437",
			AccountName:       accountName,
			PermissionSetArn:  "arn:aws:sso:::permissionSet/ssoins-itest/ps-" + permissionSetName,
			PermissionSetName: permissionSetName,
		},
		RequestedAt:     "2026-12-01T09:00:00.000Z",
		DurationSeconds: 3600,
		Reason:          "incident",
		State:           "approved",
		DisplayState:    "granted",
		Promotion: &api.RequestPromotion{
			PromotionID: promotionID,
			Status:      status,
			StartedAt:   "2026-12-01T09:00:05.000Z",
			ExpiresAt:   expiresAt,
		},
	}
}

func TestExtendPromotionClientRequest(t *testing.T) {
	capture := &actionRequestCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.capture(r)
		writeJSON(t, w, http.StatusAccepted, acceptedResponse(), nil)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)

	response, err := client.ExtendPromotion(context.Background(), "GRANT#1", 3600, "key-1")
	if err != nil {
		t.Fatalf("ExtendPromotion() error = %v", err)
	}
	if response.State != "accepted" {
		t.Fatalf("response = %+v, want accepted", response)
	}
	requests := capture.snapshot()
	if len(requests) != 1 || requests[0].Method != http.MethodPost {
		t.Fatalf("requests = %+v, want one POST", requests)
	}
	if requests[0].EscapedPath != "/api/v1/cli/promotions/GRANT%231/extend" {
		t.Fatalf("escaped path = %q, want encoded promotion id", requests[0].EscapedPath)
	}
	if requests[0].IdempotencyKey != "key-1" {
		t.Fatalf("Idempotency-Key = %q, want key-1", requests[0].IdempotencyKey)
	}
	if requests[0].Authorization != "Bearer test-access-token" {
		t.Fatalf("Authorization = %q, want bearer token", requests[0].Authorization)
	}
	if requests[0].Body != `{"extraDurationSeconds":3600}` {
		t.Fatalf("body = %q, want exact extend body", requests[0].Body)
	}
	if requests[0].ContentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", requests[0].ContentType)
	}
}

func TestEndPromotionClientRequestSendsNoBody(t *testing.T) {
	capture := &actionRequestCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.capture(r)
		writeJSON(t, w, http.StatusAccepted, acceptedResponse(), nil)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	if _, err := client.EndPromotion(context.Background(), "GRANT#1", "key-end"); err != nil {
		t.Fatalf("EndPromotion() error = %v", err)
	}
	requests := capture.snapshot()
	if len(requests) != 1 || requests[0].Method != http.MethodPost {
		t.Fatalf("requests = %+v, want one POST", requests)
	}
	if requests[0].EscapedPath != "/api/v1/cli/promotions/GRANT%231/end" || requests[0].IdempotencyKey != "key-end" || requests[0].Body != "" {
		t.Fatalf("end request = %+v", requests[0])
	}
}

func TestDecideApprovalClientRequest(t *testing.T) {
	capture := &actionRequestCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.capture(r)
		writeJSON(t, w, http.StatusAccepted, acceptedResponse(), nil)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	if _, err := client.DecideApproval(context.Background(), "approval#1", api.ApprovalDecisionDenied, "key-deny"); err != nil {
		t.Fatalf("DecideApproval() error = %v", err)
	}
	requests := capture.snapshot()
	if len(requests) != 1 || requests[0].Method != http.MethodPost {
		t.Fatalf("requests = %+v, want one POST", requests)
	}
	if requests[0].EscapedPath != "/api/v1/cli/approvals/approval%231/decision" || requests[0].IdempotencyKey != "key-deny" {
		t.Fatalf("decision request = %+v", requests[0])
	}
	if requests[0].Body != `{"decision":"denied"}` {
		t.Fatalf("body = %q, want exact decision body", requests[0].Body)
	}
}

func TestActionClientValidatesInputsWithoutCallingAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server must not be called for invalid client input: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	if _, err := client.ExtendPromotion(context.Background(), "", 3600, "key"); err == nil {
		t.Fatal("ExtendPromotion() with empty id error = nil, want error")
	}
	if _, err := client.ExtendPromotion(context.Background(), "promo-1", 0, "key"); err == nil {
		t.Fatal("ExtendPromotion() with zero duration error = nil, want error")
	}
	if _, err := client.ExtendPromotion(context.Background(), "promo-1", 60, " "); err == nil {
		t.Fatal("ExtendPromotion() with blank idempotency key error = nil, want error")
	}
	if _, err := client.EndPromotion(context.Background(), "promo-1", strings.Repeat("x", 257)); err == nil {
		t.Fatal("EndPromotion() with oversized idempotency key error = nil, want error")
	}
	for _, decision := range []api.ApprovalDecision{api.ApprovalDecision("maybe"), ""} {
		if _, err := client.DecideApproval(context.Background(), "approval-1", decision, "key"); err == nil {
			t.Fatalf("DecideApproval() with decision %q error = nil, want error", decision)
		}
	}
}

func TestActionClientRejectsUnexpectedAcceptedState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusAccepted, api.ActionAcceptedResponse{State: "pending"}, nil)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	_, err := client.ExtendPromotion(context.Background(), "promo-1", 60, "key")
	if err == nil || !strings.Contains(err.Error(), "unexpected state") {
		t.Fatalf("ExtendPromotion() error = %v, want unexpected state error", err)
	}
}

func TestListApprovalsClientRequest(t *testing.T) {
	want := api.Approval{
		ApprovalID: "request-1",
		AccountPermissionSet: api.AccountPermissionSet{
			AccountID:         "267047063437",
			AccountName:       "the_wilmotts",
			PermissionSetArn:  "arn:aws:sso:::permissionSet/ssoins-itest/ps-admin",
			PermissionSetName: "JitGuard-Admin",
		},
		RequesterEmail:  "requester@test.com",
		Reason:          "incident response",
		RequestedAt:     "2026-12-01T09:00:00.000Z",
		DurationSeconds: 3600,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/cli/approvals" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-access-token" {
			t.Errorf("Authorization = %q, want bearer token", r.Header.Get("Authorization"))
		}
		writeJSON(t, w, http.StatusOK, api.ApprovalsResponse{Approvals: []api.Approval{want}}, nil)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	approvals, err := client.ListApprovals(context.Background())
	if err != nil {
		t.Fatalf("ListApprovals() error = %v", err)
	}
	if len(approvals) != 1 || approvals[0] != want {
		t.Fatalf("approvals = %+v, want %+v", approvals, want)
	}
}

func TestListApprovalsClientEmptyArrayIsNotNil(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, api.ApprovalsResponse{Approvals: []api.Approval{}}, nil)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	approvals, err := client.ListApprovals(context.Background())
	if err != nil {
		t.Fatalf("ListApprovals() error = %v", err)
	}
	if approvals == nil || len(approvals) != 0 {
		t.Fatalf("approvals = %#v, want non-nil empty slice", approvals)
	}
}

func TestListActivePromotionsClientFollowsPagesAndFiltersActive(t *testing.T) {
	capture := &actionRequestCapture{}
	pageTwo := requestSummary("promo-2", "prod", "ReadOnly", "active", "2026-12-01T12:00:00.000Z")
	pageOneItems := []api.RequestSummary{
		requestSummary("promo-1", "dev", "Admin", "active", "2026-12-01T11:00:00.000Z"),
		requestSummary("promo-9", "old", "Old", "completed", ""),
		{
			AccessRequestID: "AR#pending",
			RequesterEmail:  "ada@example.com",
			PromotedEmail:   "ada@example.com",
			AccountPermissionSet: api.AccountPermissionSet{
				AccountID:         "444",
				AccountName:       "none",
				PermissionSetArn:  "arn:ps-none",
				PermissionSetName: "None",
			},
			RequestedAt:     "2026-12-01T09:00:00.000Z",
			DurationSeconds: 3600,
			Reason:          "incident",
			State:           "pending_approval",
			DisplayState:    "pending_approval",
			Promotion:       nil,
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.capture(r)
		if r.URL.Path != "/api/v1/cli/requests" {
			t.Errorf("path = %q, want /api/v1/cli/requests", r.URL.Path)
		}
		if r.URL.Query().Get("status") != "active" || r.URL.Query().Get("limit") != "100" {
			t.Errorf("query = %q, want status=active and limit=100", r.URL.RawQuery)
		}
		if r.URL.Query().Get("cursor") == "cursor-1" {
			writeJSON(t, w, http.StatusOK, api.RequestsPage{
				Items:      []api.RequestSummary{pageTwo},
				NextCursor: nil,
			}, nil)
			return
		}
		cursor := "cursor-1"
		writeJSON(t, w, http.StatusOK, api.RequestsPage{
			Items:      pageOneItems,
			NextCursor: &cursor,
		}, nil)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	promotions, err := client.ListActivePromotions(context.Background())
	if err != nil {
		t.Fatalf("ListActivePromotions() error = %v", err)
	}
	if len(promotions) != 2 {
		t.Fatalf("promotions = %+v, want 2 active Promotions across pages", promotions)
	}
	if promotions[0].PromotionID != "promo-1" || promotions[0].AccountName != "dev" || promotions[0].PermissionSetName != "Admin" || promotions[0].ExpiresAt != "2026-12-01T11:00:00.000Z" {
		t.Fatalf("promotions[0] = %+v", promotions[0])
	}
	if promotions[1].PromotionID != "promo-2" || promotions[1].AccountName != "prod" || promotions[1].PermissionSetName != "ReadOnly" {
		t.Fatalf("promotions[1] = %+v", promotions[1])
	}
	requests := capture.snapshot()
	if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodGet {
		t.Fatalf("requests = %+v, want two GET pages", requests)
	}
	if !strings.Contains(requests[0].Query, "status=active") || !strings.Contains(requests[1].Query, "cursor=cursor-1") {
		t.Fatalf("queries = %q then %q, want active page then cursor page", requests[0].Query, requests[1].Query)
	}
}
