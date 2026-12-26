package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

func writeAPIProblem(t *testing.T, w http.ResponseWriter, status int, problem api.Problem) {
	t.Helper()
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(problem); err != nil {
		t.Errorf("encode problem response: %v", err)
	}
}

func refreshTokenResponse(accessToken string) api.TokenResponse {
	return api.TokenResponse{
		AccessToken:          accessToken,
		RefreshToken:         "new-refresh",
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC),
		ExpiresInSeconds:     900,
		SessionID:            "session-1",
	}
}

func saveCredentials(t *testing.T, store *memoryStore, endpoint string) {
	t.Helper()
	if err := store.Save(t.Context(), credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            "session-1",
		AccessToken:          "old-access",
		RefreshToken:         "refresh",
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 45, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("store.Save() error = %v", err)
	}
}

func TestListSessionsGetsOwnSessionsWithAuth(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	timestamps := []string{"2026-12-01T10:00:00.000Z", "2026-12-01T10:10:00.000Z"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		writeJSON(t, w, http.StatusOK, api.CliSessionsResponse{Sessions: []api.CliSession{
			{
				SessionID:   "session-1",
				DeviceLabel: "laptop-1",
				Platform:    "linux/amd64",
				CLIVersion:  "0.1.0",
				Status:      "active",
				CreatedAt:   timestamps[0],
				LastUsedAt:  timestamps[1],
				Current:     true,
			},
			{
				SessionID:   "session-2",
				DeviceLabel: "old",
				Platform:    "darwin/arm64",
				CLIVersion:  "0.0.9",
				Status:      "revoked",
				CreatedAt:   "2026-10-01T09:00:00.000Z",
				LastUsedAt:  "2026-10-02T09:30:00.000Z",
				RevokedAt:   "2026-10-03T12:00:00.000Z",
			},
		}}, nil)
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "access-token"})

	response, err := client.ListSessions(t.Context())
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/v1/cli/sessions" {
		t.Fatalf("request = %s %s, want GET /api/v1/cli/sessions", gotMethod, gotPath)
	}
	if gotAuth != "Bearer access-token" {
		t.Fatalf("Authorization = %q, want Bearer access-token", gotAuth)
	}
	if len(response.Sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(response.Sessions))
	}
	first := response.Sessions[0]
	if first.SessionID != "session-1" || first.DeviceLabel != "laptop-1" || first.Platform != "linux/amd64" || first.CLIVersion != "0.1.0" || first.Status != "active" || !first.Current || first.RevokedAt != "" {
		t.Fatalf("first session = %+v", first)
	}
	if first.CreatedAt != timestamps[0] || first.LastUsedAt != timestamps[1] {
		t.Fatalf("first session timestamps = %+v", first)
	}
	second := response.Sessions[1]
	if second.SessionID != "session-2" || second.Status != "revoked" || second.Current || second.RevokedAt != "2026-10-03T12:00:00.000Z" {
		t.Fatalf("second session = %+v", second)
	}
}

func TestListSessionsEmptyResponseReturnsEmptySlice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, api.CliSessionsResponse{}, nil)
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "access-token"})
	response, err := client.ListSessions(t.Context())
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	if response.Sessions == nil || len(response.Sessions) != 0 {
		t.Fatalf("Sessions = %#v, want empty non-nil slice", response.Sessions)
	}
}

func TestRevokeSessionDeletesSessionAndDecodesResponse(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		writeJSON(t, w, http.StatusOK, api.CliSessionRevokeResponse{
			OK:        true,
			SessionID: "session-1",
			Status:    "revoked",
		}, nil)
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "access-token"})
	response, err := client.RevokeSession(t.Context(), "session-1")
	if err != nil {
		t.Fatalf("RevokeSession() error = %v", err)
	}
	if gotMethod != http.MethodDelete || gotPath != "/api/v1/cli/sessions/session-1" {
		t.Fatalf("request = %s %s, want DELETE /api/v1/cli/sessions/session-1", gotMethod, gotPath)
	}
	if gotAuth != "Bearer access-token" {
		t.Fatalf("Authorization = %q, want Bearer access-token", gotAuth)
	}
	if !response.OK || response.SessionID != "session-1" || response.Status != "revoked" {
		t.Fatalf("response = %+v", response)
	}
}

func TestRevokeSessionRejectsMalformedSuccessBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"sessionId":"session-1"}`))
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "access-token"})
	if _, err := client.RevokeSession(t.Context(), "session-1"); err == nil {
		t.Fatal("RevokeSession() error = nil, want malformed response error")
	}
}

func TestAuthenticatedDoRefreshesOn403AuthorizerRejection(t *testing.T) {
	const newAccess = "jgi_cli_at_new"
	var mu sync.Mutex
	var sessionsAuth []string
	refreshRequests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/sessions":
			auth := r.Header.Get("Authorization")
			mu.Lock()
			sessionsAuth = append(sessionsAuth, auth)
			mu.Unlock()
			if auth != "Bearer "+newAccess {
				writeAPIProblem(t, w, http.StatusForbidden, api.Problem{
					Title:  "Forbidden",
					Status: http.StatusForbidden,
					Error:  "Forbidden",
					Detail: "Forbidden",
				})
				return
			}
			writeJSON(t, w, http.StatusOK, api.CliSessionsResponse{}, nil)
		case "/api/v1/cli/auth/token":
			mu.Lock()
			refreshRequests++
			mu.Unlock()
			writeJSON(t, w, http.StatusOK, refreshTokenResponse(newAccess), nil)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	endpoint := apiEndpoint(t, server.URL)
	store := &memoryStore{}
	saveCredentials(t, store, endpoint)
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(api.NewSessionSource(store, client))

	if _, err := client.ListSessions(t.Context()); err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	mu.Lock()
	auths := append([]string(nil), sessionsAuth...)
	refreshes := refreshRequests
	mu.Unlock()
	if len(auths) != 2 || auths[0] != "Bearer old-access" || auths[1] != "Bearer "+newAccess {
		t.Fatalf("session Authorization headers = %v, want old then refreshed", auths)
	}
	if refreshes != 1 {
		t.Fatalf("refresh requests = %d, want 1", refreshes)
	}
	updated, err := store.Load(t.Context(), endpoint)
	if err != nil {
		t.Fatalf("store.Load() error = %v", err)
	}
	if updated.AccessToken != newAccess {
		t.Fatalf("stored AccessToken = %q, want %q", updated.AccessToken, newAccess)
	}
}

func TestAuthenticatedDoReportsPersistent403AfterRefreshAsForbiddenAPIError(t *testing.T) {
	var requests, refreshes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/sessions":
			requests.Add(1)
			writeAPIProblem(t, w, http.StatusForbidden, api.Problem{
				Title:  "Forbidden",
				Status: http.StatusForbidden,
				Error:  "Forbidden",
				Detail: "The Customer is not active",
			})
		case "/api/v1/cli/auth/token":
			refreshes.Add(1)
			writeJSON(t, w, http.StatusOK, refreshTokenResponse("fresh-access"), nil)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	endpoint := apiEndpoint(t, server.URL)
	store := &memoryStore{}
	saveCredentials(t, store, endpoint)
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(api.NewSessionSource(store, client))

	err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
	if errors.Is(err, api.ErrSessionExpired) {
		t.Fatalf("Do() error = %v, must not be ErrSessionExpired", err)
	}
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("Do() error = %v (%T), want *api.APIError", err, err)
	}
	if apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("StatusCode = %d, want 403", apiErr.StatusCode)
	}
	if apiErr.ErrorCode() != "Forbidden" {
		t.Fatalf("ErrorCode() = %q, want Forbidden", apiErr.ErrorCode())
	}
	if !strings.Contains(err.Error(), "The Customer is not active") {
		t.Fatalf("Do() error = %q, want server detail", err.Error())
	}
	if strings.Contains(err.Error(), "jitguard login") {
		t.Fatalf("Do() error = %q, must not include re-login instruction", err.Error())
	}
	if gotRequests, gotRefreshes := requests.Load(), refreshes.Load(); gotRequests != 2 || gotRefreshes != 1 {
		t.Fatalf("requests = %d, refreshes = %d, want 2 and 1", gotRequests, gotRefreshes)
	}
}

func TestAuthenticatedDoMapsRefreshSessionEndingErrorsToErrSessionExpired(t *testing.T) {
	cases := []struct {
		name   string
		code   api.ErrorCode
		detail string
	}{
		{
			name:   "invalid grant",
			code:   "invalid_grant",
			detail: "The device code or refresh token is invalid.",
		},
		{
			name:   "expired token",
			code:   "expired_token",
			detail: "The enrolment code has expired. Run jitguard login again.",
		},
		{
			name:   "access denied",
			code:   "access_denied",
			detail: "The enrolment was refused.",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var requests, refreshes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/cli/sessions":
					requests.Add(1)
					writeAPIProblem(t, w, http.StatusUnauthorized, api.Problem{
						Title:  "Unauthorized",
						Status: http.StatusUnauthorized,
						Error:  "unauthorized",
						Detail: "token expired",
					})
				case "/api/v1/cli/auth/token":
					refreshes.Add(1)
					writeAPIProblem(t, w, http.StatusBadRequest, api.Problem{
						Title:  "Bad Request",
						Status: http.StatusBadRequest,
						Error:  tt.code,
						Detail: tt.detail,
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			endpoint := apiEndpoint(t, server.URL)
			store := &memoryStore{}
			saveCredentials(t, store, endpoint)
			client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			client.SetTokenSource(api.NewSessionSource(store, client))

			err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
			if !errors.Is(err, api.ErrSessionExpired) {
				t.Fatalf("Do() error = %v, want ErrSessionExpired", err)
			}
			if !strings.Contains(err.Error(), tt.detail) {
				t.Fatalf("Do() error = %q, want detail %q", err.Error(), tt.detail)
			}
			if !strings.Contains(err.Error(), "jitguard login") {
				t.Fatalf("Do() error = %q, want re-login instruction", err.Error())
			}
			if gotRequests, gotRefreshes := requests.Load(), refreshes.Load(); gotRequests != 1 || gotRefreshes != 1 {
				t.Fatalf("requests = %d, refreshes = %d, want 1 and 1", gotRequests, gotRefreshes)
			}
		})
	}
}

func TestAuthenticatedDoSurfacesNonSessionEndingRefreshErrorsAsAPIError(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		code       api.ErrorCode
		detail     string
		title      string
		retryAfter string
	}{
		{
			name:   "invalid request",
			status: http.StatusBadRequest,
			code:   "invalid_request",
			detail: "Invalid request body",
			title:  "Bad Request",
		},
		{
			name:   "forbidden",
			status: http.StatusForbidden,
			code:   "Forbidden",
			detail: "The Customer is not active",
			title:  "Forbidden",
		},
		{
			name:   "not found",
			status: http.StatusNotFound,
			code:   "not_found",
			detail: "Not Found",
			title:  "Not Found",
		},
		{
			name:   "method not allowed",
			status: http.StatusMethodNotAllowed,
			code:   "method_not_allowed",
			detail: "Method not allowed",
			title:  "Method Not Allowed",
		},
		{
			name:       "rate limited",
			status:     http.StatusTooManyRequests,
			code:       "rate_limited",
			detail:     "Too many requests",
			title:      "Too Many Requests",
			retryAfter: "30",
		},
		{
			name:   "internal error",
			status: http.StatusInternalServerError,
			code:   "internal_error",
			detail: "The request could not be completed.",
			title:  "Internal Server Error",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var requests, refreshes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/cli/sessions":
					requests.Add(1)
					writeAPIProblem(t, w, http.StatusUnauthorized, api.Problem{
						Title:  "Unauthorized",
						Status: http.StatusUnauthorized,
						Error:  "unauthorized",
						Detail: "token expired",
					})
				case "/api/v1/cli/auth/token":
					refreshes.Add(1)
					if tt.retryAfter != "" {
						w.Header().Set("Retry-After", tt.retryAfter)
					}
					writeAPIProblem(t, w, tt.status, api.Problem{
						Title:  tt.title,
						Status: tt.status,
						Error:  tt.code,
						Detail: tt.detail,
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			endpoint := apiEndpoint(t, server.URL)
			store := &memoryStore{}
			saveCredentials(t, store, endpoint)
			client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			client.SetTokenSource(api.NewSessionSource(store, client))

			err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
			if errors.Is(err, api.ErrSessionExpired) {
				t.Fatalf("Do() error = %v, must not be ErrSessionExpired", err)
			}
			var apiErr *api.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("Do() error = %v (%T), want *api.APIError", err, err)
			}
			if apiErr.StatusCode != tt.status {
				t.Fatalf("StatusCode = %d, want %d", apiErr.StatusCode, tt.status)
			}
			if apiErr.ErrorCode() != tt.code {
				t.Fatalf("ErrorCode() = %q, want %q", apiErr.ErrorCode(), tt.code)
			}
			if !strings.Contains(err.Error(), tt.detail) {
				t.Fatalf("Do() error = %q, want detail %q", err.Error(), tt.detail)
			}
			if strings.Contains(err.Error(), "jitguard login") {
				t.Fatalf("Do() error = %q, must not include re-login instruction", err.Error())
			}
			if gotRequests, gotRefreshes := requests.Load(), refreshes.Load(); gotRequests != 1 || gotRefreshes != 1 {
				t.Fatalf("requests = %d, refreshes = %d, want 1 and 1", gotRequests, gotRefreshes)
			}
			if tt.retryAfter != "" && apiErr.RetryAfter != 30*time.Second {
				t.Fatalf("RetryAfter = %v, want 30s", apiErr.RetryAfter)
			}
		})
	}
}
