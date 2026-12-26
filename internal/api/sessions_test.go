package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

func TestTicket660ListSessionsGetsOwnSessionsWithAuth(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sessions":[{"sessionId":"session-1","deviceLabel":"laptop-1","platform":"linux/amd64","cliVersion":"0.1.0","status":"active","createdAt":"2026-12-01T10:00:00.000Z","lastUsedAt":"2026-12-01T10:10:00.000Z","current":true},{"sessionId":"session-2","deviceLabel":"old","platform":"darwin/arm64","cliVersion":"0.0.9","status":"revoked","createdAt":"2026-10-01T09:00:00.000Z","lastUsedAt":"2026-10-02T09:30:00.000Z","current":false,"revokedAt":"2026-10-03T12:00:00.000Z"}]}`))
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
	if first.CreatedAt != "2026-12-01T10:00:00.000Z" || first.LastUsedAt != "2026-12-01T10:10:00.000Z" {
		t.Fatalf("first session timestamps = %+v", first)
	}
	second := response.Sessions[1]
	if second.SessionID != "session-2" || second.Status != "revoked" || second.Current || second.RevokedAt != "2026-10-03T12:00:00.000Z" {
		t.Fatalf("second session = %+v", second)
	}
}

func TestTicket660ListSessionsEmptyResponseReturnsEmptySlice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sessions":[]}`))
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

func TestTicket660RevokeSessionDeletesSessionAndDecodesResponse(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"sessionId":"session-1","status":"revoked"}`))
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

func TestTicket660RevokeSessionRejectsMalformedSuccessBody(t *testing.T) {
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

func TestTicket660AuthenticatedDoRefreshesOn403AuthorizerRejection(t *testing.T) {
	const (
		oldAccess = "jgi_cli_at_old"
		newAccess = "jgi_cli_at_new"
	)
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
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sessions":[]}`))
		case "/api/v1/cli/auth/token":
			mu.Lock()
			refreshRequests++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ticket660TokenResponseWith(newAccess))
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
		RefreshToken:         "old-refresh",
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

	if _, err := client.ListSessions(t.Context()); err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	mu.Lock()
	auths := append([]string(nil), sessionsAuth...)
	refreshes := refreshRequests
	mu.Unlock()
	if len(auths) != 2 || auths[0] != "Bearer "+oldAccess || auths[1] != "Bearer "+newAccess {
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

func TestTicket660AuthenticatedDoMapsUnresolved403AfterRefreshToErrSessionExpired(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	refreshes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/sessions":
			mu.Lock()
			requests++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
		case "/api/v1/cli/auth/token":
			mu.Lock()
			refreshes++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(ticket660TokenResponseWith("fresh-access"))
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
		AccessToken:          "old-access",
		RefreshToken:         "refresh",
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

	err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
	if !errors.Is(err, api.ErrSessionExpired) {
		t.Fatalf("Do() error = %v, want ErrSessionExpired", err)
	}
	if !strings.Contains(err.Error(), "jitguard login") {
		t.Fatalf("Do() error = %q, want re-login instruction", err.Error())
	}
	mu.Lock()
	gotRequests, gotRefreshes := requests, refreshes
	mu.Unlock()
	if gotRequests != 2 || gotRefreshes != 1 {
		t.Fatalf("requests = %d, refreshes = %d, want 2 and 1", gotRequests, gotRefreshes)
	}
}

func TestTicket660AuthenticatedDoMapsRefreshRejectionToErrSessionExpired(t *testing.T) {
	for _, refreshStatus := range []int{http.StatusUnauthorized, http.StatusNotFound} {
		t.Run(http.StatusText(refreshStatus), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/problem+json")
				if r.URL.Path == "/api/v1/cli/auth/token" {
					w.WriteHeader(refreshStatus)
					_ = json.NewEncoder(w).Encode(map[string]any{"message": http.StatusText(refreshStatus)})
					return
				}
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
			}))
			defer server.Close()

			endpoint := apiEndpoint(t, server.URL)
			store := &memoryStore{}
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
			client, err := api.NewClient(api.Options{Endpoint: server.URL, Version: "0.1.0"})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			client.SetTokenSource(api.NewSessionSource(store, client))
			err = client.Do(t.Context(), http.MethodGet, "/sessions", nil, nil)
			if !errors.Is(err, api.ErrSessionExpired) {
				t.Fatalf("Do() error = %v, want ErrSessionExpired", err)
			}
		})
	}
}

func ticket660TokenResponseWith(accessToken string) map[string]any {
	return map[string]any{
		"accessToken":          accessToken,
		"refreshToken":         "new-refresh",
		"tokenType":            "Bearer",
		"accessTokenExpiresAt": "2026-12-01T11:00:00.000Z",
		"expiresInSeconds":     900,
		"sessionId":            "session-1",
	}
}
