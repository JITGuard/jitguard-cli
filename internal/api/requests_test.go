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
)

const (
	requestTestRequestedAt = "2026-12-01T10:00:00.000Z"
	requestTestUpdatedAt   = "2026-12-01T10:00:01.000Z"
)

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
				AccessRequestID: id,
				RequesterEmail:  "cli-user@test.com",
				PromotedEmail:   "cli-user@test.com",
				AccountPermissionSet: api.AccountPermissionSet{
					AccountID:         "267047063437",
					AccountName:       "the_wilmotts",
					PermissionSetArn:  "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
					PermissionSetName: "JitGuard-Admin",
				},
				RequestedAt:     requestTestRequestedAt,
				DurationSeconds: 7200,
				Reason:          "incident response",
				State:           "pending_approval",
				DisplayState:    api.DisplayStatePendingApproval,
				Promotion:       nil,
			},
			UpdatedAt: requestTestUpdatedAt,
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
	page, err := client.ListRequests(t.Context(), api.RequestStatusActive, 100)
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
