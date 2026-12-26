package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

func requestSummaryResponse(id string) map[string]any {
	return map[string]any{
		"accessRequestId":   id,
		"requesterEmail":    "ada@example.com",
		"promotedEmail":     "ada@example.com",
		"accountId":         "267047063437",
		"accountName":       "the_wilmotts",
		"permissionSetArn":  "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
		"permissionSetName": "JitGuard-Admin",
		"requestedAt":       "2026-12-01T10:00:00.000Z",
		"durationSeconds":   7200,
		"reason":            "incident response",
		"state":             "approved",
		"outcome":           "approved",
		"displayState":      "granted",
		"promotion": map[string]any{
			"promotionId":     "GRANT#evt-1",
			"status":          "active",
			"startedAt":       "2026-12-01T10:00:05.000Z",
			"expiresAt":       "2026-12-01T12:00:05.000Z",
			"demotionPending": false,
		},
	}
}

func requestDetailResponse(id string) map[string]any {
	detail := requestSummaryResponse(id)
	detail["requesterDisplayName"] = "Ada Lovelace"
	detail["ruleId"] = "rule-1"
	detail["approvalId"] = "approval-1"
	detail["promotionId"] = "GRANT#evt-1"
	detail["updatedAt"] = "2026-12-01T10:00:05.000Z"
	detail["resolvedAt"] = "2026-12-01T10:00:01.000Z"
	return detail
}

func TestListRequestsEncodesQueryAndDecodesPage(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	var gotQuery map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotQuery = map[string]string{}
		for key, values := range r.URL.Query() {
			gotQuery[key] = strings.Join(values, ",")
		}
		writeJSON(t, w, http.StatusOK, map[string]any{
			"items":      []any{requestSummaryResponse("AR#evt-1")},
			"nextCursor": "cursor-next",
		}, map[string]string{
			"X-JitGuard-CLI-Latest-Version":  "0.1.0",
			"X-JitGuard-CLI-Minimum-Version": "0.1.0",
		})
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "access-token"})

	page, err := client.ListRequests(t.Context(), api.ListRequestsOptions{
		Status: "pending_approval",
		Limit:  50,
		Cursor: "cursor-abc",
	})
	if err != nil {
		t.Fatalf("ListRequests() error = %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/v1/cli/requests" {
		t.Fatalf("request = %s %s, want GET /api/v1/cli/requests", gotMethod, gotPath)
	}
	if gotAuth != "Bearer access-token" {
		t.Fatalf("Authorization = %q, want Bearer access-token", gotAuth)
	}
	wantQuery := map[string]string{
		"status": "pending_approval",
		"limit":  "50",
		"cursor": "cursor-abc",
	}
	for key, want := range wantQuery {
		if gotQuery[key] != want {
			t.Fatalf("query %s = %q, want %q (all=%v)", key, gotQuery[key], want, gotQuery)
		}
	}
	if len(page.Items) != 1 {
		t.Fatalf("len(page.Items) = %d, want 1", len(page.Items))
	}
	item := page.Items[0]
	if item.AccessRequestID != "AR#evt-1" || item.DisplayState != "granted" || item.State != "approved" || item.Outcome != "approved" {
		t.Fatalf("item = %+v", item)
	}
	if item.AccountID != "267047063437" || item.AccountName != "the_wilmotts" || item.PermissionSetName != "JitGuard-Admin" || item.PermissionSetARN != "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin" {
		t.Fatalf("item display fields = %+v", item)
	}
	if item.DurationSeconds != 7200 || item.Reason != "incident response" {
		t.Fatalf("item request fields = %+v", item)
	}
	if item.RequestedAt.Year() != 2026 || item.RequestedAt.Month() != 12 || item.RequestedAt.Day() != 1 || item.RequestedAt.Hour() != 10 {
		t.Fatalf("item.RequestedAt = %v", item.RequestedAt)
	}
	if item.Promotion == nil || item.Promotion.PromotionID != "GRANT#evt-1" || item.Promotion.Status != "active" {
		t.Fatalf("item.Promotion = %+v", item.Promotion)
	}
	if item.Promotion.ExpiresAt == nil || item.Promotion.ExpiresAt.Hour() != 12 {
		t.Fatalf("item.Promotion.ExpiresAt = %v", item.Promotion.ExpiresAt)
	}
	if page.NextCursor == nil || *page.NextCursor != "cursor-next" {
		t.Fatalf("page.NextCursor = %v, want cursor-next", page.NextCursor)
	}
}

func TestListRequestsOmitsEmptyQueryAndHandlesNullCursor(t *testing.T) {
	var rawQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		writeJSON(t, w, http.StatusOK, map[string]any{"items": []any{}, "nextCursor": nil}, nil)
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "access-token"})
	page, err := client.ListRequests(t.Context(), api.ListRequestsOptions{})
	if err != nil {
		t.Fatalf("ListRequests() error = %v", err)
	}
	if rawQuery != "" {
		t.Fatalf("raw query = %q, want empty", rawQuery)
	}
	if len(page.Items) != 0 || page.NextCursor != nil {
		t.Fatalf("page = %+v, want empty page with nil cursor", page)
	}
}

func TestGetRequestEscapesIDAndSendsWaitSeconds(t *testing.T) {
	tests := []struct {
		name        string
		waitSeconds int
		wantQuery   bool
	}{
		{name: "watch wait", waitSeconds: 20, wantQuery: true},
		{name: "immediate", waitSeconds: 0, wantQuery: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotMethod, gotPath, gotURI, gotRawPath string
			var gotWait string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotRawPath = r.URL.RawPath
				gotURI = r.RequestURI
				gotWait = r.URL.Query().Get("waitSeconds")
				if _, present := r.URL.Query()["waitSeconds"]; present != tt.wantQuery {
					t.Errorf("waitSeconds query present = %v, want %v (URI %q)", present, tt.wantQuery, r.RequestURI)
				}
				writeJSON(t, w, http.StatusOK, requestDetailResponse("AR#evt#1"), nil)
			}))
			defer server.Close()

			client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			client.SetTokenSource(stubTokenSource{access: "access-token"})
			detail, err := client.GetRequest(t.Context(), "AR#evt#1", tt.waitSeconds)
			if err != nil {
				t.Fatalf("GetRequest() error = %v", err)
			}
			if gotMethod != http.MethodGet {
				t.Fatalf("method = %q, want GET", gotMethod)
			}
			if gotPath != "/api/v1/cli/requests/AR#evt#1" {
				t.Fatalf("decoded path = %q, want /api/v1/cli/requests/AR#evt#1 (raw %q)", gotPath, gotRawPath)
			}
			if !strings.Contains(gotURI, "AR%23evt%231") {
				t.Fatalf("RequestURI = %q, want escaped AR%%23evt%%231", gotURI)
			}
			if tt.wantQuery && gotWait != "20" {
				t.Fatalf("waitSeconds = %q, want 20", gotWait)
			}
			if detail.AccessRequestID != "AR#evt#1" || detail.DisplayState != "granted" || detail.RequesterDisplayName != "Ada Lovelace" {
				t.Fatalf("detail = %+v", detail)
			}
			if detail.RuleID != "rule-1" || detail.ApprovalID != "approval-1" || detail.PromotionID != "GRANT#evt-1" {
				t.Fatalf("detail ids = %+v", detail)
			}
			if detail.Promotion == nil || detail.Promotion.PromotionID != "GRANT#evt-1" || detail.Promotion.Status != "active" {
				t.Fatalf("detail.Promotion = %+v", detail.Promotion)
			}
		})
	}
}

func TestGetRequestSurfacesNotFoundAndInvalidResponse(t *testing.T) {
	t.Run("404 problem", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"title":     "Not Found",
				"status":    404,
				"detail":    "Access request not found.",
				"error":     "not_found",
				"requestId": "req-404",
			})
		}))
		defer server.Close()
		client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		client.SetTokenSource(stubTokenSource{access: "access-token"})
		_, err = client.GetRequest(t.Context(), "AR#missing", 0)
		var apiErr *api.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("GetRequest() error = %v (%T), want *api.APIError", err, err)
		}
		if apiErr.StatusCode != http.StatusNotFound || apiErr.ErrorCode() != "not_found" {
			t.Fatalf("APIError = %+v", apiErr)
		}
	})

	t.Run("missing accessRequestId", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(t, w, http.StatusOK, map[string]any{"displayState": "checking"}, nil)
		}))
		defer server.Close()
		client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		client.SetTokenSource(stubTokenSource{access: "access-token"})
		_, err = client.GetRequest(t.Context(), "AR#evt-1", 0)
		if err == nil || !strings.Contains(err.Error(), "accessRequestId") {
			t.Fatalf("GetRequest() error = %v, want missing accessRequestId error", err)
		}
	})
}
