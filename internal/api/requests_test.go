package api_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
	"github.com/JITGuard/jitguard-cli/internal/testutil"
)

func responseHeaders() map[string]string {
	return map[string]string{
		api.HeaderLatestVersion:  "0.1.0",
		api.HeaderMinimumVersion: "0.1.0",
	}
}

func grantedRequestSummary(id string) api.RequestSummary {
	promotion := testutil.Promotion(
		"GRANT#evt-1",
		"active",
		testutil.MustTime("2026-12-01T10:00:05Z"),
		testutil.WithPromotionExpiresAt(testutil.MustTime("2026-12-01T12:00:05Z")),
		testutil.WithPromotionDemotionPending(false),
	)
	return testutil.Summary(
		id,
		"granted",
		testutil.MustTime("2026-12-01T10:00:00Z"),
		testutil.WithDurationSeconds(7200),
		testutil.WithReason("incident response"),
		testutil.WithPromotion(promotion),
	)
}

func requestDetail(id string) api.RequestDetail {
	return testutil.DetailFrom(
		grantedRequestSummary(id),
		testutil.WithRequesterDisplayName("Ada Lovelace"),
		testutil.WithRuleID("rule-1"),
		testutil.WithApprovalID("approval-1"),
		testutil.WithPromotionID("GRANT#evt-1"),
		testutil.WithUpdatedAt(testutil.MustTime("2026-12-01T10:00:05Z")),
		testutil.WithResolvedAt(testutil.MustTime("2026-12-01T10:00:01Z")),
	)
}

func credentialsFor(endpoint, access, refresh string) credstore.Credentials {
	return credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            "session-1",
		AccessToken:          access,
		RefreshToken:         refresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
	}
}

func newAuthedClient(t *testing.T, endpoint string) *api.Client {
	t.Helper()
	client, err := api.NewClient(api.Options{Endpoint: endpoint, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "test-access-token"})
	return client
}

func requestOptionFixture() api.RequestOption {
	return api.RequestOption{
		AccountID:          "267047063437",
		AccountName:        "the_wilmotts",
		PermissionSetARN:   "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
		PermissionSetName:  "JitGuard-Admin",
		MaxDurationSeconds: 172800,
		ReasonRequired:     false,
	}
}

func TestRequestOptionsSendsAuthenticatedGETAndDecodesOptions(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		writeJSON(t, w, http.StatusOK, api.RequestOptionsResponse{
			Options: []api.RequestOption{requestOptionFixture()},
		}, nil)
	}))
	defer server.Close()

	client := newAuthedClient(t, server.URL)
	options, err := client.RequestOptions(t.Context())
	if err != nil {
		t.Fatalf("RequestOptions() error = %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/v1/cli/request-options" {
		t.Fatalf("request = %s %s, want GET /api/v1/cli/request-options", gotMethod, gotPath)
	}
	if gotAuth != "Bearer test-access-token" {
		t.Fatalf("Authorization = %q, want bearer token", gotAuth)
	}
	if len(options.Options) != 1 {
		t.Fatalf("options = %+v, want 1 option", options.Options)
	}
	got := options.Options[0]
	want := requestOptionFixture()
	if got != want {
		t.Fatalf("option = %+v, want %+v", got, want)
	}
}

func TestSubmitRequestSendsRawPayloadAndIdempotencyKey(t *testing.T) {
	var gotMethod, gotPath, gotKey, gotContentType string
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotKey = r.Header.Get("Idempotency-Key")
		gotContentType = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		writeJSON(t, w, http.StatusAccepted, api.CreateRequestResponse{
			AccessRequestID: "AR#01J8ZINTERACTION00000001",
			State:           "accepted",
		}, nil)
	}))
	defer server.Close()

	payload, err := json.Marshal(api.CreateRequestInput{
		AccountID:        "267047063437",
		PermissionSetARN: "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
		DurationSeconds:  7200,
		Reason:           "incident response",
	})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	client := newAuthedClient(t, server.URL)
	response, err := client.SubmitRequest(t.Context(), "idem-key-1", payload)
	if err != nil {
		t.Fatalf("SubmitRequest() error = %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/v1/cli/requests" {
		t.Fatalf("request = %s %s, want POST /api/v1/cli/requests", gotMethod, gotPath)
	}
	if gotKey != "idem-key-1" {
		t.Fatalf("Idempotency-Key = %q, want idem-key-1", gotKey)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if string(gotBody) != string(payload) {
		t.Fatalf("body = %q, want exact payload %q", gotBody, payload)
	}
	wantResponse := api.CreateRequestResponse{AccessRequestID: "AR#01J8ZINTERACTION00000001", State: "accepted"}
	if *response != wantResponse {
		t.Fatalf("response = %+v, want %+v", *response, wantResponse)
	}
}

func TestSubmitRequestSurfacesProblemExtensions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(api.Problem{
			Status:             400,
			Title:              "Bad Request",
			Detail:             "The requested duration exceeds the 48-hour maximum.",
			Error:              api.ErrorCodeDurationExceeded,
			MaxDurationSeconds: 172800,
			Field:              "durationSeconds",
			RequestID:          "req-1",
		})
	}))
	defer server.Close()

	client := newAuthedClient(t, server.URL)
	_, err := client.SubmitRequest(t.Context(), "key", []byte(`{}`))
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("SubmitRequest() error = %v (%T), want *api.APIError", err, err)
	}
	if apiErr.ErrorCode() != api.ErrorCodeDurationExceeded {
		t.Fatalf("ErrorCode() = %q, want duration_exceeded", apiErr.ErrorCode())
	}
	if apiErr.Problem.MaxDurationSeconds != 172800 {
		t.Fatalf("MaxDurationSeconds = %d, want 172800", apiErr.Problem.MaxDurationSeconds)
	}
	if apiErr.Problem.Field != "durationSeconds" {
		t.Fatalf("Field = %q, want durationSeconds", apiErr.Problem.Field)
	}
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
		writeJSON(t, w, http.StatusOK, api.RequestsPage{
			Items:      []api.RequestSummary{grantedRequestSummary("AR#evt-1")},
			NextCursor: testutil.StringPtr("cursor-next"),
		}, responseHeaders())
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
		Since:  "2026-11-30T00:00:00Z",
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
		"since":  "2026-11-30T00:00:00Z",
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
	if item.AccountID != testutil.AccountID || item.AccountName != testutil.AccountName || item.PermissionSetName != testutil.PermissionSetName || item.PermissionSetARN != testutil.PermissionSetARN {
		t.Fatalf("item display fields = %+v", item)
	}
	if item.DurationSeconds != 7200 || item.Reason != "incident response" {
		t.Fatalf("item request fields = %+v", item)
	}
	if !item.RequestedAt.Equal(testutil.MustTime("2026-12-01T10:00:00Z")) {
		t.Fatalf("item.RequestedAt = %v", item.RequestedAt)
	}
	if item.Promotion == nil || item.Promotion.PromotionID != "GRANT#evt-1" || item.Promotion.Status != "active" {
		t.Fatalf("item.Promotion = %+v", item.Promotion)
	}
	if item.Promotion.ExpiresAt == nil || !item.Promotion.ExpiresAt.Equal(testutil.MustTime("2026-12-01T12:00:05Z")) {
		t.Fatalf("item.Promotion.ExpiresAt = %v", item.Promotion.ExpiresAt)
	}
	if item.Promotion.DemotionPending == nil || *item.Promotion.DemotionPending {
		t.Fatalf("item.Promotion.DemotionPending = %v, want false", item.Promotion.DemotionPending)
	}
	if page.NextCursor == nil || *page.NextCursor != "cursor-next" {
		t.Fatalf("page.NextCursor = %v, want cursor-next", page.NextCursor)
	}
}

func TestListRequestsOmitsEmptyQueryAndHandlesNullCursor(t *testing.T) {
	var rawQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		writeJSON(t, w, http.StatusOK, api.RequestsPage{Items: []api.RequestSummary{}, NextCursor: nil}, nil)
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

func TestListRequestsDecodesApprovalExpiresAt(t *testing.T) {
	approvalExpiry := testutil.MustTime("2026-12-01T18:00:00Z")
	pending := testutil.Summary(
		"AR#pending",
		"pending_approval",
		testutil.MustTime("2026-12-01T10:00:00Z"),
		testutil.WithApprovalExpiresAt(approvalExpiry),
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, api.RequestsPage{Items: []api.RequestSummary{pending}}, nil)
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "access-token"})
	page, err := client.ListRequests(t.Context(), api.ListRequestsOptions{Status: "pending_approval"})
	if err != nil {
		t.Fatalf("ListRequests() error = %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].ApprovalExpiresAt == nil || !page.Items[0].ApprovalExpiresAt.Equal(approvalExpiry) {
		t.Fatalf("page.Items = %+v, want approvalExpiresAt %v", page.Items, approvalExpiry)
	}
}

func TestListRequestsSendsStatusAndLimitQuery(t *testing.T) {
	var gotPath, gotStatus, gotLimit string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotPath = r.URL.Path
		gotStatus = r.URL.Query().Get("status")
		gotLimit = r.URL.Query().Get("limit")
		mu.Unlock()
		writeJSON(t, w, http.StatusOK, api.RequestsPage{
			Items:      []api.RequestSummary{},
			NextCursor: nil,
		}, nil)
	}))
	defer server.Close()

	client := newAuthedClient(t, server.URL)
	page, err := client.ListRequests(t.Context(), api.ListRequestsOptions{Status: api.RequestStatusActive, Limit: 100})
	if err != nil {
		t.Fatalf("ListRequests() error = %v", err)
	}
	if gotPath != "/api/v1/cli/requests" || gotStatus != api.RequestStatusActive || gotLimit != "100" {
		t.Fatalf("request = path %q status %q limit %q", gotPath, gotStatus, gotLimit)
	}
	if len(page.Items) != 0 {
		t.Fatalf("items = %+v, want empty", page.Items)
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
				writeJSON(t, w, http.StatusOK, requestDetail("AR#evt#1"), nil)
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
			if !detail.UpdatedAt.Equal(testutil.MustTime("2026-12-01T10:00:05Z")) {
				t.Fatalf("detail.UpdatedAt = %v", detail.UpdatedAt)
			}
			if detail.ResolvedAt == nil || !detail.ResolvedAt.Equal(testutil.MustTime("2026-12-01T10:00:01Z")) {
				t.Fatalf("detail.ResolvedAt = %v", detail.ResolvedAt)
			}
		})
	}
}

func TestGetRequestDecodesApprovalExpiresAt(t *testing.T) {
	approvalExpiry := testutil.MustTime("2026-12-01T18:00:00Z")
	detail := testutil.DetailFrom(testutil.Summary(
		"AR#pending",
		"pending_approval",
		testutil.MustTime("2026-12-01T10:00:00Z"),
		testutil.WithApprovalExpiresAt(approvalExpiry),
	), testutil.WithApprovalID("approval-1"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, detail, nil)
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "access-token"})
	got, err := client.GetRequest(t.Context(), "AR#pending", 0)
	if err != nil {
		t.Fatalf("GetRequest() error = %v", err)
	}
	if got.ApprovalExpiresAt == nil || !got.ApprovalExpiresAt.Equal(approvalExpiry) {
		t.Fatalf("ApprovalExpiresAt = %v, want %v", got.ApprovalExpiresAt, approvalExpiry)
	}
}

func TestGetRequestSurfacesNotFoundAndInvalidResponse(t *testing.T) {
	t.Run("404 problem", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Problem{
				Title:     "Not Found",
				Status:    http.StatusNotFound,
				Detail:    "Access request not found.",
				Error:     "not_found",
				RequestID: "req-404",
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
			writeJSON(t, w, http.StatusOK, api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "checking"}}, nil)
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

func TestGetRequestEscapesAccessRequestIDAndSendsWaitSeconds(t *testing.T) {
	const id = "AR#01J8ZINTERACTION00000001"
	var gotPath, gotEscapedPath, gotWait, gotMethod string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotEscapedPath = r.URL.EscapedPath()
		gotWait = r.URL.Query().Get("waitSeconds")
		writeJSON(t, w, http.StatusOK, api.RequestDetail{
			RequestSummary: api.RequestSummary{
				AccessRequestID:   id,
				RequesterEmail:    "cli-user@test.com",
				PromotedEmail:     "cli-user@test.com",
				AccountID:         "267047063437",
				AccountName:       "the_wilmotts",
				PermissionSetARN:  "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
				PermissionSetName: "JitGuard-Admin",
				RequestedAt:       testutil.MustTime("2026-12-01T10:00:00Z"),
				DurationSeconds:   7200,
				Reason:            "incident response",
				State:             "pending_approval",
				DisplayState:      api.DisplayStatePendingApproval,
				Promotion:         nil,
			},
			UpdatedAt: testutil.MustTime("2026-12-01T10:00:01Z"),
		}, nil)
	}))
	defer server.Close()

	client := newAuthedClient(t, server.URL)
	detail, err := client.GetRequest(t.Context(), id, 5)
	if err != nil {
		t.Fatalf("GetRequest() error = %v", err)
	}
	if gotMethod != http.MethodGet {
		t.Fatalf("method = %q, want GET", gotMethod)
	}
	if gotPath != "/api/v1/cli/requests/"+id {
		t.Fatalf("decoded path = %q, want /api/v1/cli/requests/%s", gotPath, id)
	}
	if !strings.Contains(gotEscapedPath, "AR%23") {
		t.Fatalf("escaped path = %q, want escaped id", gotEscapedPath)
	}
	if gotWait != "5" {
		t.Fatalf("waitSeconds = %q, want 5", gotWait)
	}
	if detail.AccessRequestID != id || detail.DisplayState != api.DisplayStatePendingApproval || detail.DurationSeconds != 7200 {
		t.Fatalf("detail = %+v", detail)
	}
	if detail.Promotion != nil {
		t.Fatalf("promotion = %+v, want nil", detail.Promotion)
	}
}

func TestSubmitRequestRetriesWithSamePayloadAfterRefresh(t *testing.T) {
	var mu sync.Mutex
	bodies := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/token":
			writeJSON(t, w, http.StatusOK, api.TokenResponse{
				AccessToken:          "new-access",
				RefreshToken:         "new-refresh",
				TokenType:            "Bearer",
				AccessTokenExpiresAt: time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC),
				ExpiresInSeconds:     900,
				SessionID:            "session-1",
			}, nil)
		case "/api/v1/cli/requests":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			bodies = append(bodies, string(body))
			mu.Unlock()
			if r.Header.Get("Authorization") == "Bearer new-access" {
				writeJSON(t, w, http.StatusAccepted, api.CreateRequestResponse{
					AccessRequestID: "AR#01J8ZINTERACTION00000001",
					State:           "accepted",
				}, nil)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()

	store := &memoryStore{}
	endpoint := apiEndpoint(t, server.URL)
	if err := store.Save(t.Context(), credentialsFor(endpoint, "old-access", "old-refresh")); err != nil {
		t.Fatalf("store.Save() error = %v", err)
	}
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(api.NewSessionSource(store, client))

	payload, err := json.Marshal(api.CreateRequestInput{
		AccountID:        "267047063437",
		PermissionSetARN: "arn",
		DurationSeconds:  3600,
	})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if _, err := client.SubmitRequest(t.Context(), "idem-refresh", payload); err != nil {
		t.Fatalf("SubmitRequest() error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("posted bodies = %d, want 2", len(bodies))
	}
	if bodies[0] != string(payload) || bodies[1] != string(payload) {
		t.Fatalf("bodies = %q, want identical payload", bodies)
	}
}
