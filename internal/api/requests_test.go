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

func requestOptionBody() map[string]any {
	return map[string]any{
		"accountId":          "267047063437",
		"accountName":        "the_wilmotts",
		"permissionSetArn":   "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
		"permissionSetName":  "JitGuard-Admin",
		"maxDurationSeconds": 172800,
		"reasonRequired":     false,
	}
}

func TestRequestOptionsSendsAuthenticatedGETAndDecodesOptions(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		writeJSON(t, w, http.StatusOK, map[string]any{"options": []any{requestOptionBody()}}, nil)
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
	if got.AccountID != "267047063437" || got.AccountName != "the_wilmotts" ||
		got.PermissionSetARN != "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin" ||
		got.PermissionSetName != "JitGuard-Admin" || got.MaxDurationSeconds != 172800 || got.ReasonRequired {
		t.Fatalf("option = %+v", got)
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
		writeJSON(t, w, http.StatusAccepted, map[string]any{
			"accessRequestId": "AR#01J8ZINTERACTION00000001",
			"state":           "accepted",
		}, nil)
	}))
	defer server.Close()

	payload := []byte(`{"accountId":"267047063437","permissionSetArn":"arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin","durationSeconds":7200,"reason":"incident response"}`)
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
	if response.AccessRequestID != "AR#01J8ZINTERACTION00000001" || response.State != "accepted" {
		t.Fatalf("response = %+v", response)
	}
}

func TestSubmitRequestSurfacesProblemExtensions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":             400,
			"title":              "Bad Request",
			"detail":             "The requested duration exceeds the 48-hour maximum.",
			"error":              "duration_exceeded",
			"maxDurationSeconds": 172800,
			"field":              "durationSeconds",
			"requestId":          "req-1",
		})
	}))
	defer server.Close()

	client := newAuthedClient(t, server.URL)
	_, err := client.SubmitRequest(t.Context(), "key", []byte(`{}`))
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("SubmitRequest() error = %v (%T), want *api.APIError", err, err)
	}
	if apiErr.ErrorCode() != "duration_exceeded" {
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
		writeJSON(t, w, http.StatusOK, map[string]any{
			"accessRequestId":   id,
			"requesterEmail":    "cli-user@test.com",
			"promotedEmail":     "cli-user@test.com",
			"accountId":         "267047063437",
			"accountName":       "the_wilmotts",
			"permissionSetArn":  "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
			"permissionSetName": "JitGuard-Admin",
			"requestedAt":       "2026-12-01T10:00:00.000Z",
			"durationSeconds":   7200,
			"reason":            "incident response",
			"state":             "pending_approval",
			"displayState":      "pending_approval",
			"promotion":         nil,
			"updatedAt":         "2026-12-01T10:00:01.000Z",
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
	if detail.AccessRequestID != id || detail.DisplayState != "pending_approval" || detail.DurationSeconds != 7200 {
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
		writeJSON(t, w, http.StatusOK, map[string]any{
			"items":      []any{},
			"nextCursor": nil,
		}, nil)
	}))
	defer server.Close()

	client := newAuthedClient(t, server.URL)
	page, err := client.ListRequests(t.Context(), "active", 100)
	if err != nil {
		t.Fatalf("ListRequests() error = %v", err)
	}
	if gotPath != "/api/v1/cli/requests" || gotStatus != "active" || gotLimit != "100" {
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
			writeJSON(t, w, http.StatusOK, map[string]any{
				"accessToken":          "new-access",
				"refreshToken":         "new-refresh",
				"tokenType":            "Bearer",
				"accessTokenExpiresAt": "2026-12-01T11:00:00.000Z",
				"expiresInSeconds":     900,
				"sessionId":            "session-1",
			}, nil)
		case "/api/v1/cli/requests":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			bodies = append(bodies, string(body))
			mu.Unlock()
			if r.Header.Get("Authorization") == "Bearer new-access" {
				writeJSON(t, w, http.StatusAccepted, map[string]any{
					"accessRequestId": "AR#01J8ZINTERACTION00000001",
					"state":           "accepted",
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

	payload := []byte(`{"accountId":"267047063437","permissionSetArn":"arn","durationSeconds":3600}`)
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
