package api_test

import (
	"context"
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

type memoryStore struct {
	mu    sync.Mutex
	creds map[string]credstore.Credentials
	saves int
}

func (m *memoryStore) Save(_ context.Context, credentials credstore.Credentials) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.creds == nil {
		m.creds = map[string]credstore.Credentials{}
	}
	m.creds[credentials.Endpoint] = credentials
	m.saves++
	return nil
}

func (m *memoryStore) Load(_ context.Context, endpoint string) (credstore.Credentials, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	credentials, ok := m.creds[endpoint]
	if !ok {
		return credstore.Credentials{}, credstore.ErrNotFound
	}
	return credentials, nil
}

func (m *memoryStore) Delete(_ context.Context, endpoint string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.creds, endpoint)
	return nil
}

type staticStore struct {
	credentials credstore.Credentials
}

func (s staticStore) Save(context.Context, credstore.Credentials) error { return nil }

func (s staticStore) Load(context.Context, string) (credstore.Credentials, error) {
	return s.credentials, nil
}

func (s staticStore) Delete(context.Context, string) error { return nil }

type stubTokenSource struct {
	access  string
	refresh error
}

func (s stubTokenSource) AccessToken(context.Context) (string, error) { return s.access, nil }

func (s stubTokenSource) Refresh(context.Context) error { return s.refresh }

func apiEndpoint(t *testing.T, serverURL string) string {
	t.Helper()
	endpoint, err := api.BuildBaseURL(serverURL)
	if err != nil {
		t.Fatalf("BuildBaseURL(%q) error = %v", serverURL, err)
	}
	return endpoint
}

func deviceResponse() map[string]any {
	return map[string]any{
		"deviceCode":          "jgi_cli_dc_secret-device-code",
		"userCode":            "ABCD-EFGH",
		"phrase":              "amber-otter-harbor",
		"expiresInSeconds":    120,
		"pollIntervalSeconds": 5,
		"expiresAt":           "2026-12-01T10:02:00.000Z",
	}
}

func tokenResponse() map[string]any {
	return map[string]any{
		"accessToken":          "jgi_cli_at_secret-access-token",
		"refreshToken":         "jgi_cli_rt_secret-refresh-token",
		"tokenType":            "Bearer",
		"accessTokenExpiresAt": "2026-12-01T10:15:00.000Z",
		"expiresInSeconds":     900,
		"sessionId":            "session-1",
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, body any, headers map[string]string) {
	t.Helper()
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Errorf("encode response: %v", err)
		}
	}
}

func TestBuildBaseURLAcceptsOriginAndAppendsVersionedCLIPrefix(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		want     string
		wantErr  bool
	}{
		{name: "origin", endpoint: "https://app.jitguard.com", want: "https://app.jitguard.com/api/v1/cli"},
		{name: "trailing slash", endpoint: "https://dev.app.jitguard.com/", want: "https://dev.app.jitguard.com/api/v1/cli"},
		{name: "already suffixed", endpoint: "https://app.jitguard.com/api/v1/cli/", want: "https://app.jitguard.com/api/v1/cli"},
		{name: "local http", endpoint: "http://127.0.0.1:8080", want: "http://127.0.0.1:8080/api/v1/cli"},
		{name: "missing scheme", endpoint: "app.jitguard.com", wantErr: true},
		{name: "wrong scheme", endpoint: "ftp://app.jitguard.com", wantErr: true},
		{name: "missing host", endpoint: "https://", wantErr: true},
		{name: "query rejected", endpoint: "https://app.jitguard.com?x=1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := api.BuildBaseURL(tt.endpoint)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("BuildBaseURL(%q) = %q, want error", tt.endpoint, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("BuildBaseURL(%q) error = %v", tt.endpoint, err)
			}
			if got != tt.want {
				t.Fatalf("BuildBaseURL(%q) = %q, want %q", tt.endpoint, got, tt.want)
			}
		})
	}
}

func TestStartDeviceAuthorizationSendsVersionHeadersAndDecodesResponse(t *testing.T) {
	var gotPath, gotUserAgent, gotVersionHeader string
	var gotBody map[string]any
	var gotContentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotUserAgent = r.Header.Get("User-Agent")
		gotVersionHeader = r.Header.Get("X-JitGuard-CLI-Version")
		gotContentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		writeJSON(t, w, http.StatusOK, deviceResponse(), map[string]string{
			"X-JitGuard-CLI-Latest-Version":  "0.1.0",
			"X-JitGuard-CLI-Minimum-Version": "0.1.0",
		})
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	started, err := client.StartDeviceAuthorization(t.Context(), api.DeviceAuthorizationRequest{
		DeviceLabel: "laptop-1",
		Platform:    "linux/amd64",
		CLIVersion:  "0.1.0",
	})
	if err != nil {
		t.Fatalf("StartDeviceAuthorization() error = %v", err)
	}

	if gotPath != "/api/v1/cli/auth/device" {
		t.Fatalf("request path = %q, want /api/v1/cli/auth/device", gotPath)
	}
	if gotUserAgent != "jitguard-cli/0.1.0" {
		t.Fatalf("User-Agent = %q, want jitguard-cli/0.1.0", gotUserAgent)
	}
	if gotVersionHeader != "0.1.0" {
		t.Fatalf("X-JitGuard-CLI-Version = %q, want 0.1.0", gotVersionHeader)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotBody["deviceLabel"] != "laptop-1" || gotBody["platform"] != "linux/amd64" || gotBody["cliVersion"] != "0.1.0" {
		t.Fatalf("request body = %v", gotBody)
	}
	if started.DeviceCode != "jgi_cli_dc_secret-device-code" || started.UserCode != "ABCD-EFGH" || started.Phrase != "amber-otter-harbor" {
		t.Fatalf("StartDeviceAuthorization() = %+v", started)
	}
	if started.ExpiresInSeconds != 120 || started.PollIntervalSeconds != 5 {
		t.Fatalf("StartDeviceAuthorization() TTL/interval = %+v", started)
	}
	if want := time.Date(2026, 12, 1, 10, 2, 0, 0, time.UTC); !started.ExpiresAt.Equal(want) {
		t.Fatalf("ExpiresAt = %v, want %v", started.ExpiresAt, want)
	}
}

func TestPollDeviceTokenSendsDeviceGrantAndReturnsTokenOnApproval(t *testing.T) {
	var gotPath, gotUserAgent, gotVersionHeader string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotUserAgent = r.Header.Get("User-Agent")
		gotVersionHeader = r.Header.Get("X-JitGuard-CLI-Version")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		writeJSON(t, w, http.StatusOK, tokenResponse(), map[string]string{
			"X-JitGuard-CLI-Latest-Version":  "0.1.0",
			"X-JitGuard-CLI-Minimum-Version": "0.1.0",
		})
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	token, err := client.PollDeviceToken(t.Context(), "jgi_cli_dc_secret-device-code")
	if err != nil {
		t.Fatalf("PollDeviceToken() error = %v", err)
	}
	if gotPath != "/api/v1/cli/auth/token" {
		t.Fatalf("request path = %q, want /api/v1/cli/auth/token", gotPath)
	}
	if gotUserAgent != "jitguard-cli/0.1.0" || gotVersionHeader != "0.1.0" {
		t.Fatalf("version headers = UA %q, header %q", gotUserAgent, gotVersionHeader)
	}
	if gotBody["grantType"] != "device_code" || gotBody["deviceCode"] != "jgi_cli_dc_secret-device-code" {
		t.Fatalf("request body = %v", gotBody)
	}
	if _, present := gotBody["refreshToken"]; present {
		t.Fatalf("device poll must not send refreshToken: %v", gotBody)
	}
	if token.AccessToken != "jgi_cli_at_secret-access-token" || token.RefreshToken != "jgi_cli_rt_secret-refresh-token" || token.SessionID != "session-1" || token.TokenType != "Bearer" {
		t.Fatalf("PollDeviceToken() = %+v", token)
	}
	if want := time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC); !token.AccessTokenExpiresAt.Equal(want) {
		t.Fatalf("AccessTokenExpiresAt = %v, want %v", token.AccessTokenExpiresAt, want)
	}
	if token.ExpiresInSeconds != 900 {
		t.Fatalf("ExpiresInSeconds = %d, want 900", token.ExpiresInSeconds)
	}
}

func TestPollDeviceTokenSurfacesContractErrorCodes(t *testing.T) {
	codes := []api.ErrorCode{
		api.ErrorCodeAuthorizationPending,
		api.ErrorCodeSlowDown,
		api.ErrorCodeExpiredToken,
		api.ErrorCodeAccessDenied,
		api.ErrorCodeInvalidGrant,
	}
	for _, code := range codes {
		t.Run(string(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"type":      "https://api.jitguard.com/problems/token",
					"title":     "Bad Request",
					"status":    400,
					"detail":    "detail for " + string(code),
					"error":     code,
					"requestId": "req-1",
				})
			}))
			defer server.Close()

			client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			_, err = client.PollDeviceToken(t.Context(), "device-code")
			var apiErr *api.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("PollDeviceToken() error = %v (%T), want *api.APIError", err, err)
			}
			if apiErr.StatusCode != http.StatusBadRequest {
				t.Fatalf("StatusCode = %d, want 400", apiErr.StatusCode)
			}
			if apiErr.ErrorCode() != code {
				t.Fatalf("ErrorCode() = %q, want %q", apiErr.ErrorCode(), code)
			}
			if !strings.Contains(apiErr.Error(), "detail for "+string(code)) {
				t.Fatalf("Error() = %q, want server detail", apiErr.Error())
			}
		})
	}
}

func TestVersionWarningWritesToStderrOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, deviceResponse(), map[string]string{
			"X-JitGuard-CLI-Latest-Version":  "0.2.0",
			"X-JitGuard-CLI-Minimum-Version": "0.1.0",
		})
	}))
	defer server.Close()

	var stderr strings.Builder
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0", Stderr: &stderr})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	for range 2 {
		if _, err := client.StartDeviceAuthorization(t.Context(), api.DeviceAuthorizationRequest{
			DeviceLabel: "laptop-1",
			Platform:    "linux/amd64",
			CLIVersion:  "0.1.0",
		}); err != nil {
			t.Fatalf("StartDeviceAuthorization() error = %v", err)
		}
	}
	got := stderr.String()
	if !strings.Contains(got, "newer JITGuard CLI") || !strings.Contains(got, "0.1.0") || !strings.Contains(got, "0.2.0") {
		t.Fatalf("stderr warning = %q, want newer-version warning with current and latest", got)
	}
	if strings.Count(got, "newer JITGuard CLI") != 1 {
		t.Fatalf("stderr warning written %d times, want once: %q", strings.Count(got, "newer JITGuard CLI"), got)
	}
}

func TestVersionWarningNotWrittenWhenCurrentIsLatestOrNewer(t *testing.T) {
	for _, latest := range []string{"0.1.0", "0.1.0-rc.1", "0.0.9"} {
		t.Run(latest, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(t, w, http.StatusOK, deviceResponse(), map[string]string{
					"X-JitGuard-CLI-Latest-Version":  latest,
					"X-JitGuard-CLI-Minimum-Version": "0.1.0",
				})
			}))
			defer server.Close()
			var stderr strings.Builder
			client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0", Stderr: &stderr})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			if _, err := client.StartDeviceAuthorization(t.Context(), api.DeviceAuthorizationRequest{
				DeviceLabel: "laptop-1",
				Platform:    "linux/amd64",
				CLIVersion:  "0.1.0",
			}); err != nil {
				t.Fatalf("StartDeviceAuthorization() error = %v", err)
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want no warning for latest %q", stderr.String(), latest)
			}
		})
	}
}

func TestVersion426ReturnsUpgradeErrorOnEveryEndpoint(t *testing.T) {
	tests := []struct {
		name string
		call func(*api.Client) error
	}{
		{
			name: "device authorization",
			call: func(c *api.Client) error {
				_, err := c.StartDeviceAuthorization(t.Context(), api.DeviceAuthorizationRequest{
					DeviceLabel: "laptop-1",
					Platform:    "linux/amd64",
					CLIVersion:  "0.1.0",
				})
				return err
			},
		},
		{
			name: "token poll",
			call: func(c *api.Client) error {
				_, err := c.PollDeviceToken(t.Context(), "device-code")
				return err
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/problem+json")
				w.Header().Set("X-JitGuard-CLI-Latest-Version", "1.2.0")
				w.Header().Set("X-JitGuard-CLI-Minimum-Version", "1.0.0")
				w.WriteHeader(http.StatusUpgradeRequired)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status":    426,
					"title":     "Upgrade Required",
					"error":     "cli_version_unsupported",
					"detail":    "JITGuard CLI 0.1.0 is below the minimum supported version 1.0.0. Upgrade the CLI to continue.",
					"requestId": "req-upgrade",
				})
			}))
			defer server.Close()

			client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			err = tt.call(client)
			var upgrade *api.VersionUnsupportedError
			if !errors.As(err, &upgrade) {
				t.Fatalf("error = %v (%T), want *api.VersionUnsupportedError", err, err)
			}
			if upgrade.ClientVersion != "0.1.0" || upgrade.MinimumVersion != "1.0.0" || upgrade.LatestVersion != "1.2.0" {
				t.Fatalf("VersionUnsupportedError = %+v", upgrade)
			}
		})
	}
}

func TestNetworkErrorIsClearAndDoesNotLeakTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	endpoint := server.URL
	server.Close()

	client, err := api.NewClient(api.Options{Endpoint: endpoint, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	_, err = client.StartDeviceAuthorization(t.Context(), api.DeviceAuthorizationRequest{
		DeviceLabel: "laptop-1",
		Platform:    "linux/amd64",
		CLIVersion:  "0.1.0",
	})
	var network *api.NetworkError
	if !errors.As(err, &network) {
		t.Fatalf("error = %v (%T), want *api.NetworkError", err, err)
	}
	if !strings.Contains(network.Error(), "could not reach JITGuard") {
		t.Fatalf("NetworkError.Error() = %q, want clear unreachable message", network.Error())
	}
}

func TestAuthenticatedDoAttachesAccessTokenAndRefreshesOnceOn401(t *testing.T) {
	const oldAccess = "jgi_cli_at_old"
	const oldRefresh = "jgi_cli_rt_old"
	const newAccess = "jgi_cli_at_new"
	const newRefresh = "jgi_cli_rt_new"

	var mu sync.Mutex
	sessionsAuth := []string{}
	refreshRequests := 0
	var refreshBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/sessions":
			auth := r.Header.Get("Authorization")
			mu.Lock()
			sessionsAuth = append(sessionsAuth, auth)
			mu.Unlock()
			if auth != "Bearer "+newAccess {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"title": "Unauthorized", "detail": "token expired", "error": "unauthorized"})
				return
			}
			writeJSON(t, w, http.StatusOK, map[string]any{"sessions": []any{}}, nil)
		case "/api/v1/cli/auth/token":
			mu.Lock()
			refreshRequests++
			mu.Unlock()
			_ = json.NewDecoder(r.Body).Decode(&refreshBody)
			writeJSON(t, w, http.StatusOK, map[string]any{
				"accessToken":          newAccess,
				"refreshToken":         newRefresh,
				"tokenType":            "Bearer",
				"accessTokenExpiresAt": "2026-12-01T11:00:00.000Z",
				"expiresInSeconds":     900,
				"sessionId":            "session-1",
			}, nil)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	endpoint := apiEndpoint(t, server.URL)
	store := &memoryStore{}
	if err := store.Save(t.Context(), credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            "session-1",
		AccessToken:          oldAccess,
		RefreshToken:         oldRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 45, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("store.Save() error = %v", err)
	}
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(api.NewSessionSource(store, client))

	var out struct {
		Sessions []any `json:"sessions"`
	}
	if err := client.Do(t.Context(), http.MethodGet, "/sessions", nil, &out); err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if len(sessionsAuth) != 2 || sessionsAuth[0] != "Bearer "+oldAccess || sessionsAuth[1] != "Bearer "+newAccess {
		t.Fatalf("session Authorization headers = %v, want old token then refreshed new token", sessionsAuth)
	}
	if refreshRequests != 1 {
		t.Fatalf("refresh requests = %d, want 1", refreshRequests)
	}
	if refreshBody["grantType"] != "refresh_token" || refreshBody["refreshToken"] != oldRefresh {
		t.Fatalf("refresh body = %v", refreshBody)
	}
	updated, err := store.Load(t.Context(), endpoint)
	if err != nil {
		t.Fatalf("store.Load() error = %v", err)
	}
	if updated.AccessToken != newAccess || updated.RefreshToken != newRefresh {
		t.Fatalf("stored credentials = %+v, want rotated tokens saved", updated)
	}
	if updated.Endpoint != endpoint {
		t.Fatalf("stored credentials endpoint = %q, want %q", updated.Endpoint, endpoint)
	}
}

func TestAuthenticatedDoWithoutLoginReturnsErrNotLoggedIn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server must not be called without stored credentials")
	}))
	defer server.Close()
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(api.NewSessionSource(&memoryStore{}, client))
	err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
	if !errors.Is(err, api.ErrNotLoggedIn) {
		t.Fatalf("Do() error = %v, want ErrNotLoggedIn", err)
	}
}

func TestAuthenticatedDoMapsRefreshInvalidGrantToErrSessionExpired(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/cli/auth/token" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant", "detail": "refresh token already used"})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	endpoint := apiEndpoint(t, server.URL)
	store := &memoryStore{}
	if err := store.Save(t.Context(), credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            "session-1",
		AccessToken:          "old-access",
		RefreshToken:         "old-refresh",
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("store.Save() error = %v", err)
	}
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(api.NewSessionSource(store, client))
	err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
	if !errors.Is(err, api.ErrSessionExpired) {
		t.Fatalf("Do() error = %v, want ErrSessionExpired", err)
	}
}

func TestAuthenticatedDoMapsTokenSourceSessionEndingErrorToErrSessionExpired(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"title": "Unauthorized", "error": "unauthorized"})
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{
		access: "access",
		refresh: &api.APIError{
			StatusCode: http.StatusBadRequest,
			Problem:    api.Problem{Error: "invalid_grant", Detail: "refresh token already used"},
		},
	})
	err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
	if !errors.Is(err, api.ErrSessionExpired) {
		t.Fatalf("Do() error = %v, want ErrSessionExpired", err)
	}
	if !strings.Contains(err.Error(), "refresh token already used") {
		t.Fatalf("Do() error = %q, want server detail", err)
	}
}

func TestAuthenticatedDoTreatsCredentialsForAnotherEndpointAsNotLoggedIn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server must not be called with credentials for another endpoint")
	}))
	defer server.Close()

	store := &memoryStore{}
	if err := store.Save(t.Context(), credstore.Credentials{
		Endpoint:             "https://dev.app.jitguard.com/api/v1/cli",
		SessionID:            "session-dev",
		AccessToken:          "dev-access",
		RefreshToken:         "dev-refresh",
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("store.Save() error = %v", err)
	}
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(api.NewSessionSource(store, client))
	err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
	if !errors.Is(err, api.ErrNotLoggedIn) {
		t.Fatalf("Do() error = %v, want ErrNotLoggedIn", err)
	}
}

func TestSessionSourceRejectsCredentialBoundToAnotherEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server must not be called for a mismatched credential")
	}))
	defer server.Close()

	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	store := staticStore{credentials: credstore.Credentials{
		Endpoint:             "https://dev.app.jitguard.com/api/v1/cli",
		SessionID:            "session-dev",
		AccessToken:          "dev-access",
		RefreshToken:         "dev-refresh",
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
	}}
	source := api.NewSessionSource(store, client)
	if _, err := source.AccessToken(t.Context()); !errors.Is(err, api.ErrNotLoggedIn) {
		t.Fatalf("AccessToken() error = %v, want ErrNotLoggedIn", err)
	}
	if err := source.Refresh(t.Context()); !errors.Is(err, api.ErrNotLoggedIn) {
		t.Fatalf("Refresh() error = %v, want ErrNotLoggedIn", err)
	}
}

func TestMalformedSuccessBodyReturnsClearError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "{not-json")
	}))
	defer server.Close()
	client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	_, err = client.PollDeviceToken(t.Context(), "device-code")
	if err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("PollDeviceToken() error = %v, want decode error", err)
	}
}
