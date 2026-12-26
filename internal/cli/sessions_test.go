package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

const (
	testSessionID2   = "session-2"
	testSessionID3   = "session-3"
	staleAccessToken = "jgi_cli_at_stale-access-token"
)

type tokenGrantRequest struct {
	GrantType    string `json:"grantType"`
	RefreshToken string `json:"refreshToken"`
}

type loggedOutEvent struct {
	Event                   string `json:"event"`
	SessionID               string `json:"sessionId"`
	AlreadyLoggedOut        bool   `json:"alreadyLoggedOut"`
	ServerRevoked           bool   `json:"serverRevoked"`
	LocalCredentialsCleared bool   `json:"localCredentialsCleared"`
}

type sessionRevokedEvent struct {
	Event                   string `json:"event"`
	SessionID               string `json:"sessionId"`
	Current                 bool   `json:"current"`
	LocalCredentialsCleared bool   `json:"localCredentialsCleared"`
}

type fakeSessionsAPI struct {
	mu sync.Mutex

	sessions []api.CliSession

	expectedAccess      string
	authRejectionStatus int
	deleteStatus        map[string]int
	deleteDetail        map[string]string

	tokenForceStatus int
	tokenForceCode   api.ErrorCode
	tokenForceDetail string

	deleted            []string
	listCalls          int
	tokenCalls         int
	listAuthHeaders    []string
	deleteAuthHeaders  []string
	tokenRequestBodies []tokenGrantRequest
}

func newFakeSessionsAPI(currentSessionID string) *fakeSessionsAPI {
	return &fakeSessionsAPI{
		sessions:            defaultSessions(currentSessionID),
		expectedAccess:      testAccess,
		authRejectionStatus: http.StatusForbidden,
		deleteStatus:        map[string]int{},
		deleteDetail:        map[string]string{},
		tokenForceStatus:    http.StatusBadRequest,
		tokenForceCode:      "invalid_grant",
		tokenForceDetail:    "The device code or refresh token is invalid.",
	}
}

func defaultSessions(currentSessionID string) []api.CliSession {
	isCurrent := func(sessionID string) bool { return sessionID == currentSessionID }
	return []api.CliSession{
		{
			SessionID:   testSessionID,
			DeviceLabel: "laptop-1",
			Platform:    "linux/amd64",
			CLIVersion:  testVersion,
			Status:      "active",
			CreatedAt:   "2026-12-01T10:00:00.000Z",
			LastUsedAt:  "2026-12-01T10:10:00.000Z",
			Current:     isCurrent(testSessionID),
		},
		{
			SessionID:   testSessionID2,
			DeviceLabel: "workstation",
			Platform:    "darwin/arm64",
			CLIVersion:  testVersion,
			Status:      "active",
			CreatedAt:   "2026-11-20T08:00:00.000Z",
			LastUsedAt:  "2026-11-25T17:30:00.000Z",
			Current:     isCurrent(testSessionID2),
		},
		{
			SessionID:   testSessionID3,
			DeviceLabel: "old-server",
			Platform:    "linux/arm64",
			CLIVersion:  "0.0.9",
			Status:      "revoked",
			CreatedAt:   "2026-10-01T09:00:00.000Z",
			LastUsedAt:  "2026-10-02T09:30:00.000Z",
			Current:     isCurrent(testSessionID3),
			RevokedAt:   "2026-10-03T12:00:00.000Z",
		},
	}
}

func refreshedTokenResponse() api.TokenResponse {
	return api.TokenResponse{
		AccessToken:          testAccess,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
		ExpiresInSeconds:     900,
		SessionID:            testSessionID,
	}
}

func (s *fakeSessionsAPI) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := map[string]string{
			api.HeaderLatestVersion:  testVersion,
			api.HeaderMinimumVersion: testVersion,
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/sessions":
			auth := r.Header.Get("Authorization")
			s.mu.Lock()
			s.listCalls++
			s.listAuthHeaders = append(s.listAuthHeaders, auth)
			expected := s.expectedAccess
			rejectionStatus := s.authRejectionStatus
			sessions := append([]api.CliSession(nil), s.sessions...)
			s.mu.Unlock()
			if auth != "Bearer "+expected {
				writeProblemWithHeaders(w, rejectionStatus, "forbidden", "The CLI session token is invalid, expired or revoked", headers)
				return
			}
			writeJSON(w, http.StatusOK, api.CliSessionsResponse{Sessions: sessions}, headers)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/cli/sessions/"):
			sessionID := strings.TrimPrefix(r.URL.Path, "/api/v1/cli/sessions/")
			auth := r.Header.Get("Authorization")
			s.mu.Lock()
			s.deleteAuthHeaders = append(s.deleteAuthHeaders, auth)
			expected := s.expectedAccess
			rejectionStatus := s.authRejectionStatus
			overrideStatus := s.deleteStatus[sessionID]
			overrideDetail := s.deleteDetail[sessionID]
			known := false
			for _, session := range s.sessions {
				if session.SessionID == sessionID {
					known = true
					break
				}
			}
			s.mu.Unlock()
			if auth != "Bearer "+expected {
				writeProblemWithHeaders(w, rejectionStatus, "forbidden", "The CLI session token is invalid, expired or revoked", headers)
				return
			}
			if overrideStatus != 0 {
				writeProblemWithHeaders(w, overrideStatus, "request_failed", overrideDetail, headers)
				return
			}
			if !known {
				writeProblemWithHeaders(w, http.StatusNotFound, "Session not found", "Session not found", headers)
				return
			}
			s.mu.Lock()
			s.deleted = append(s.deleted, sessionID)
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, api.CliSessionRevokeResponse{
				OK:        true,
				SessionID: sessionID,
				Status:    "revoked",
			}, headers)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/auth/token":
			var body tokenGrantRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.mu.Lock()
			s.tokenCalls++
			s.tokenRequestBodies = append(s.tokenRequestBodies, body)
			status := s.tokenForceStatus
			code := s.tokenForceCode
			detail := s.tokenForceDetail
			s.mu.Unlock()
			if status != 0 {
				writeProblemWithHeaders(w, status, code, detail, headers)
				return
			}
			writeJSON(w, http.StatusOK, refreshedTokenResponse(), headers)
		default:
			http.NotFound(w, r)
		}
	})
}

func writeProblemWithHeaders(w http.ResponseWriter, status int, code api.ErrorCode, detail string, headers map[string]string) {
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	writeProblem(w, status, code, detail)
}

func (s *fakeSessionsAPI) snapshot() (listCalls, tokenCalls int, deleted []string, listAuth, deleteAuth []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listCalls, s.tokenCalls, append([]string(nil), s.deleted...), append([]string(nil), s.listAuthHeaders...), append([]string(nil), s.deleteAuthHeaders...)
}

func seedCredentials(t *testing.T, h *harness, sessionID, accessToken string) credstore.Credentials {
	t.Helper()
	credentials := credstore.Credentials{
		Endpoint:             h.server.URL + "/api/v1/cli",
		SessionID:            sessionID,
		AccessToken:          accessToken,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
	}
	if err := h.store.Save(context.Background(), credentials); err != nil {
		t.Fatalf("seed credentials: %v", err)
	}
	return credentials
}

func lineContaining(output, substring string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, substring) {
			return line
		}
	}
	return ""
}

func TestLogoutRevokesCurrentSessionAndClearsCredentials(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("logout", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	_, _, deleted, _, deleteAuth := apiServer.snapshot()
	if len(deleted) != 1 || deleted[0] != testSessionID {
		t.Fatalf("deleted sessions = %v, want [%s]", deleted, testSessionID)
	}
	if len(deleteAuth) != 1 || deleteAuth[0] != "Bearer "+testAccess {
		t.Fatalf("delete Authorization headers = %v, want Bearer access token", deleteAuth)
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("credentials still present after logout")
	}
	stdout := h.stdout.String()
	for _, want := range []string{"Logged out", testSessionID, "revoked", "credentials"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty on successful logout", h.stderr.String())
	}
	if strings.Contains(stdout, testAccess) || strings.Contains(h.stderr.String(), testAccess) || strings.Contains(stdout, testRefresh) || strings.Contains(h.stderr.String(), testRefresh) {
		t.Fatalf("token leaked on logout: stdout=%q stderr=%q", stdout, h.stderr.String())
	}
}

func TestLogoutWithoutStoredSessionIsGraceful(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())

	code := h.run("logout", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	_, _, deleted, listAuth, deleteAuth := apiServer.snapshot()
	if len(deleted) != 0 || len(listAuth) != 0 || len(deleteAuth) != 0 {
		t.Fatalf("server calls on no-session logout: deleted=%v listAuth=%v deleteAuth=%v", deleted, listAuth, deleteAuth)
	}
	if !strings.Contains(h.stdout.String(), "Already logged out") || !strings.Contains(h.stdout.String(), "no stored CLI session") {
		t.Fatalf("stdout = %q, want already-logged-out message", h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestLogoutJSONWithoutStoredSessionReportsAlreadyLoggedOut(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())

	code := h.run("logout", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	var event loggedOutEvent
	if err := json.Unmarshal(h.stdout.Bytes(), &event); err != nil {
		t.Fatalf("logout --json stdout = %q: %v", h.stdout.String(), err)
	}
	if event.Event != "logged_out" || !event.AlreadyLoggedOut || event.ServerRevoked {
		t.Fatalf("logout JSON event = %+v", event)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestLogoutWithUnrefreshableSessionIsGraceful(t *testing.T) {
	cases := []struct {
		name        string
		rejectCode  int
		refreshCode api.ErrorCode
		detail      string
	}{
		{
			name:        "expired refresh token",
			rejectCode:  http.StatusForbidden,
			refreshCode: "expired_token",
			detail:      "The enrolment code has expired. Run jitguard login again.",
		},
		{
			name:        "invalid refresh token",
			rejectCode:  http.StatusForbidden,
			refreshCode: "invalid_grant",
			detail:      "The device code or refresh token is invalid.",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			apiServer := newFakeSessionsAPI(testSessionID)
			apiServer.authRejectionStatus = tt.rejectCode
			apiServer.tokenForceCode = tt.refreshCode
			apiServer.tokenForceDetail = tt.detail
			h := newHarness(t, apiServer.handler())
			seedCredentials(t, h, testSessionID, staleAccessToken)

			code := h.run("logout", "--endpoint", h.server.URL)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
			}
			if _, _, present := h.store.snapshot(); present {
				t.Fatal("credentials still present after already-invalid logout")
			}
			_, tokenCalls, _, _, _ := apiServer.snapshot()
			if tokenCalls != 1 {
				t.Fatalf("refresh token calls = %d, want 1", tokenCalls)
			}
			combined := h.stdout.String() + h.stderr.String()
			for _, want := range []string{"Logged out", testSessionID, "expired", "revoked", "credentials"} {
				if !strings.Contains(combined, want) {
					t.Fatalf("output = %q, want it to contain %q", combined, want)
				}
			}
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty for already-invalid session", h.stderr.String())
			}
		})
	}
}

func TestLogoutWhenSessionNoLongerExistsIsGraceful(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	apiServer.deleteStatus[testSessionID] = http.StatusNotFound
	apiServer.deleteDetail[testSessionID] = "Session not found"
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("logout", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("credentials still present after missing-session logout")
	}
	combined := h.stdout.String() + h.stderr.String()
	for _, want := range []string{"Logged out", testSessionID, "already", "credentials"} {
		if !strings.Contains(combined, want) {
			t.Fatalf("output = %q, want it to contain %q", combined, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty for missing session", h.stderr.String())
	}
}

func TestLogoutWhenServerUnreachableClearsCredentialsAndWarns(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)
	h.server.Close()

	code := h.run("logout", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("credentials still present after server-unreachable logout")
	}
	stderr := h.stderr.String()
	for _, want := range []string{"server-side revocation could not be confirmed", testSessionID, "cleared", "Slack", "console"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	if strings.Contains(h.stdout.String(), testAccess) || strings.Contains(stderr, testAccess) || strings.Contains(h.stdout.String(), testRefresh) || strings.Contains(stderr, testRefresh) {
		t.Fatalf("token leaked after failed logout: stdout=%q stderr=%q", h.stdout.String(), stderr)
	}
}

func TestLogoutWhenServerErrorsClearsCredentialsAndWarns(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	apiServer.deleteStatus[testSessionID] = http.StatusInternalServerError
	apiServer.deleteDetail[testSessionID] = "The service could not complete the request."
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("logout", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("credentials still present after server-error logout")
	}
	stderr := h.stderr.String()
	for _, want := range []string{"server-side revocation could not be confirmed", testSessionID, "The service could not complete the request.", "Slack", "console"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
}

func TestLogoutWhenVersionUnsupportedWarnsAndExitsUpgradeRequired(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		name := "human"
		if jsonMode {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || !strings.HasPrefix(r.URL.Path, "/api/v1/cli/sessions/") {
					http.NotFound(w, r)
					return
				}
				w.Header().Set(api.HeaderLatestVersion, "1.2.0")
				w.Header().Set(api.HeaderMinimumVersion, "1.0.0")
				writeProblem(w, http.StatusUpgradeRequired, "cli_version_unsupported", "JITGuard CLI 0.1.0 is below the minimum supported version 1.0.0. Upgrade the CLI to continue.")
			})
			h := newHarness(t, handler)
			seedCredentials(t, h, testSessionID, testAccess)
			args := []string{"logout", "--endpoint", h.server.URL}
			if jsonMode {
				args = []string{"logout", "--json", "--endpoint", h.server.URL}
			}

			code := h.run(args...)
			if code != 4 {
				t.Fatalf("exit code = %d, want 4; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
			}
			if _, _, present := h.store.snapshot(); present {
				t.Fatal("credentials still present after 426 logout")
			}
			stderr := h.stderr.String()
			for _, want := range []string{
				"server-side revocation could not be confirmed",
				testSessionID,
				"Slack",
				"console",
				"minimum supported version 1.0.0",
				"Upgrade",
			} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
				}
			}
			if strings.Contains(stderr, testAccess) || strings.Contains(stderr, testRefresh) || strings.Contains(h.stdout.String(), testAccess) || strings.Contains(h.stdout.String(), testRefresh) {
				t.Fatalf("token leaked on 426 logout: stdout=%q stderr=%q", h.stdout.String(), stderr)
			}
		})
	}
}

func TestLogoutWhenRefreshErrorIsNotSessionEndingWarnsAndClearsCredentials(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	apiServer.tokenForceStatus = http.StatusInternalServerError
	apiServer.tokenForceCode = "internal_error"
	apiServer.tokenForceDetail = "The request could not be completed."
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, staleAccessToken)

	code := h.run("logout", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("credentials still present after failed logout")
	}
	_, tokenCalls, _, _, _ := apiServer.snapshot()
	if tokenCalls != 1 {
		t.Fatalf("refresh token calls = %d, want 1", tokenCalls)
	}
	stderr := h.stderr.String()
	for _, want := range []string{"server-side revocation could not be confirmed", testSessionID, "The request could not be completed.", "Slack", "console"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "expired or was revoked") {
		t.Fatalf("stderr = %q, must not report a non-session-ending refresh failure as expiry", stderr)
	}
	if !strings.Contains(h.stdout.String(), "Logged out locally") {
		t.Fatalf("stdout = %q, want local logout message", h.stdout.String())
	}
}

func TestLogoutJSONReportsStructuredEvent(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("logout", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	var event loggedOutEvent
	if err := json.Unmarshal(h.stdout.Bytes(), &event); err != nil {
		t.Fatalf("logout --json stdout = %q: %v", h.stdout.String(), err)
	}
	if event.Event != "logged_out" || event.SessionID != testSessionID || !event.ServerRevoked || !event.LocalCredentialsCleared || event.AlreadyLoggedOut {
		t.Fatalf("logout JSON event = %+v", event)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("credentials still present after logout --json")
	}
}

func TestLogoutJSONWhenServerUnreachableReportsEventAndWarning(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)
	h.server.Close()

	code := h.run("logout", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	var event loggedOutEvent
	if err := json.Unmarshal(h.stdout.Bytes(), &event); err != nil {
		t.Fatalf("logout --json stdout = %q: %v", h.stdout.String(), err)
	}
	if event.Event != "logged_out" || event.SessionID != testSessionID || event.ServerRevoked || !event.LocalCredentialsCleared {
		t.Fatalf("logout JSON event = %+v", event)
	}
	if !strings.Contains(h.stderr.String(), "server-side revocation could not be confirmed") {
		t.Fatalf("stderr = %q, want non-confirmation warning", h.stderr.String())
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("credentials still present after unreachable logout --json")
	}
}

func TestLogoutWithIncompleteStoredCredentialsReportsAlreadyLoggedOut(t *testing.T) {
	cases := []struct {
		name        string
		sessionID   string
		accessToken string
	}{
		{name: "missing session id", sessionID: "", accessToken: testAccess},
		{name: "missing access token", sessionID: testSessionID, accessToken: ""},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			apiServer := newFakeSessionsAPI(testSessionID)
			h := newHarness(t, apiServer.handler())
			seedCredentials(t, h, tt.sessionID, tt.accessToken)

			code := h.run("logout", "--endpoint", h.server.URL)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
			}
			listCalls, tokenCalls, _, listAuth, deleteAuth := apiServer.snapshot()
			if listCalls != 0 || tokenCalls != 0 || len(listAuth) != 0 || len(deleteAuth) != 0 {
				t.Fatalf("server called with incomplete credentials: list=%d token=%d listAuth=%v deleteAuth=%v", listCalls, tokenCalls, listAuth, deleteAuth)
			}
			if !strings.Contains(h.stdout.String(), "Already logged out") {
				t.Fatalf("stdout = %q, want already-logged-out message", h.stdout.String())
			}
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", h.stderr.String())
			}
		})
	}
}

func TestDevicesListsOwnSessions(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	listCalls, tokenCalls, _, listAuth, _ := apiServer.snapshot()
	if listCalls != 1 || tokenCalls != 0 {
		t.Fatalf("list calls = %d, token calls = %d, want 1 and 0", listCalls, tokenCalls)
	}
	if len(listAuth) != 1 || listAuth[0] != "Bearer "+testAccess {
		t.Fatalf("list Authorization headers = %v, want Bearer access token", listAuth)
	}
	stdout := h.stdout.String()
	for _, want := range []string{
		testSessionID, "laptop-1", "linux/amd64", testVersion, "active", "2026-12-01T10:00:00.000Z", "2026-12-01T10:10:00.000Z",
		testSessionID2, "workstation", "darwin/arm64", "2026-11-20T08:00:00.000Z", "2026-11-25T17:30:00.000Z",
		testSessionID3, "old-server", "linux/arm64", "0.0.9", "revoked", "2026-10-01T09:00:00.000Z", "2026-10-02T09:30:00.000Z",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	if strings.Contains(stdout, testAccess) || strings.Contains(stdout, testRefresh) {
		t.Fatalf("token leaked in devices output: %q", stdout)
	}
}

func TestDevicesMarksServerCurrentSession(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID2)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	stdout := h.stdout.String()
	if line := lineContaining(stdout, testSessionID2); !strings.Contains(line, "current") {
		t.Fatalf("current session line = %q, want it marked current\nstdout=%q", line, stdout)
	}
	for _, id := range []string{testSessionID, testSessionID3} {
		if line := lineContaining(stdout, id); strings.Contains(line, "current") {
			t.Fatalf("non-current session line = %q, must not be marked current", line)
		}
	}
}

func TestDevicesHandlesEmptySessionList(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	apiServer.sessions = []api.CliSession{}
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if !strings.Contains(h.stdout.String(), "No CLI sessions found.") {
		t.Fatalf("stdout = %q, want empty-list message", h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestDevicesJSONReturnsStructuredSessions(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID2)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	if strings.Contains(h.stdout.String(), "DEVICE\t") || strings.Contains(h.stdout.String(), "CURRENT\t") {
		t.Fatalf("stdout = %q, want JSON only", h.stdout.String())
	}
	var payload api.CliSessionsResponse
	if err := json.Unmarshal(h.stdout.Bytes(), &payload); err != nil {
		t.Fatalf("devices --json stdout = %q: %v", h.stdout.String(), err)
	}
	want := defaultSessions(testSessionID2)
	if !reflect.DeepEqual(payload.Sessions, want) {
		t.Fatalf("sessions = %+v, want %+v", payload.Sessions, want)
	}
	if !payload.Sessions[1].Current || payload.Sessions[0].Current {
		t.Fatalf("current flags = %+v, want server current session preserved", payload.Sessions)
	}
	if strings.Contains(h.stdout.String(), testAccess) || strings.Contains(h.stdout.String(), testRefresh) {
		t.Fatalf("token leaked in devices JSON: %q", h.stdout.String())
	}
}

func TestDevicesRevokeOwnSessionKeepsLocalCredentials(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "revoke", testSessionID2, "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	_, _, deleted, _, deleteAuth := apiServer.snapshot()
	if len(deleted) != 1 || deleted[0] != testSessionID2 {
		t.Fatalf("deleted sessions = %v, want [%s]", deleted, testSessionID2)
	}
	if len(deleteAuth) != 1 || deleteAuth[0] != "Bearer "+testAccess {
		t.Fatalf("delete Authorization headers = %v, want Bearer access token", deleteAuth)
	}
	credentials, _, present := h.store.snapshot()
	if !present || credentials.SessionID != testSessionID {
		t.Fatalf("stored credentials present=%v session=%q, want own credentials kept", present, credentials.SessionID)
	}
	if !strings.Contains(h.stdout.String(), "Revoked") || !strings.Contains(h.stdout.String(), testSessionID2) {
		t.Fatalf("stdout = %q, want revoked session message", h.stdout.String())
	}
	if strings.Contains(h.stdout.String(), "signed out") || strings.Contains(h.stdout.String(), "cleared") {
		t.Fatalf("stdout = %q, must not claim local sign-out for another session", h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestDevicesRevokeCurrentSessionClearsLocalCredentials(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "revoke", testSessionID, "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	_, _, deleted, _, _ := apiServer.snapshot()
	if len(deleted) != 1 || deleted[0] != testSessionID {
		t.Fatalf("deleted sessions = %v, want [%s]", deleted, testSessionID)
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("local credentials still present after revoking the current session")
	}
	stdout := h.stdout.String()
	for _, want := range []string{"Revoked", testSessionID, "signed out", "credentials", "cleared"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	if strings.Contains(stdout, testAccess) || strings.Contains(stdout, testRefresh) {
		t.Fatalf("token leaked in revoke output: %q", stdout)
	}
}

func TestDevicesRevokeJSONReportsStructuredResult(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "--json", "revoke", testSessionID, "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("local credentials still present after revoking the current session")
	}
	var event sessionRevokedEvent
	if err := json.Unmarshal(h.stdout.Bytes(), &event); err != nil {
		t.Fatalf("devices revoke --json stdout = %q: %v", h.stdout.String(), err)
	}
	if event.Event != "session_revoked" || event.SessionID != testSessionID || !event.Current || !event.LocalCredentialsCleared {
		t.Fatalf("revoke JSON event = %+v", event)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	if strings.Contains(h.stdout.String(), testAccess) || strings.Contains(h.stdout.String(), testRefresh) {
		t.Fatalf("token leaked in revoke JSON: %q", h.stdout.String())
	}
}

func TestDevicesRevokeUnknownSessionFailsClearly(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "revoke", "session-unknown", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	stderr := h.stderr.String()
	for _, want := range []string{"session-unknown", "not found", "does not belong"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	_, _, deleted, _, _ := apiServer.snapshot()
	if len(deleted) != 0 {
		t.Fatalf("deleted sessions = %v, want none", deleted)
	}
	if _, _, present := h.store.snapshot(); !present {
		t.Fatal("local credentials cleared after failed revoke")
	}
	if strings.Contains(stderr, testAccess) || strings.Contains(stderr, testRefresh) {
		t.Fatalf("token leaked in error: %q", stderr)
	}
}

func TestDevicesRevokeForeignSessionFailsClearly(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	apiServer.deleteStatus["session-other-user"] = http.StatusNotFound
	apiServer.deleteDetail["session-other-user"] = "Session not found"
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "revoke", "session-other-user", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "session-other-user") || (!strings.Contains(stderr, "not found") && !strings.Contains(stderr, "does not belong")) {
		t.Fatalf("stderr = %q, want clear foreign/not-owned error", stderr)
	}
	if _, _, present := h.store.snapshot(); !present {
		t.Fatal("local credentials cleared after unauthorised revoke")
	}
}

func TestDevicesRevokeForbiddenSessionReportsForbiddenError(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	apiServer.tokenForceStatus = 0
	apiServer.deleteStatus[testSessionID2] = http.StatusForbidden
	apiServer.deleteDetail[testSessionID2] = "The Customer is not active"
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "revoke", testSessionID2, "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	stderr := h.stderr.String()
	for _, want := range []string{testSessionID2, "forbidden", "The Customer is not active"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "expired or was revoked") || strings.Contains(stderr, "jitguard login") {
		t.Fatalf("stderr = %q, must not report forbidden as session expiry", stderr)
	}
	_, tokenCalls, deleted, _, deleteAuth := apiServer.snapshot()
	if tokenCalls != 1 || len(deleted) != 0 || len(deleteAuth) != 2 {
		t.Fatalf("server calls: token=%d deleted=%v deleteAuth=%d, want refresh and one retry without deletion", tokenCalls, deleted, len(deleteAuth))
	}
	if _, _, present := h.store.snapshot(); !present {
		t.Fatal("local credentials cleared after forbidden revoke")
	}
	if strings.Contains(stderr, testAccess) || strings.Contains(stderr, testRefresh) {
		t.Fatalf("token leaked in error: %q", stderr)
	}
}

func TestDevicesRevokeRequiresOneSessionID(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing id", args: []string{"devices", "revoke"}, want: "requires a session id"},
		{name: "blank id", args: []string{"devices", "revoke", "  "}, want: "requires a session id"},
		{name: "too many ids", args: []string{"devices", "revoke", testSessionID, testSessionID2}, want: "exactly one session id"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			apiServer := newFakeSessionsAPI(testSessionID)
			h := newHarness(t, apiServer.handler())
			seedCredentials(t, h, testSessionID, testAccess)
			args := append(append([]string(nil), tt.args...), "--endpoint", h.server.URL)

			code := h.run(args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
			}
			if !strings.Contains(h.stderr.String(), tt.want) {
				t.Fatalf("stderr = %q, want it to contain %q", h.stderr.String(), tt.want)
			}
			listCalls, tokenCalls, _, _, deleteAuth := apiServer.snapshot()
			if listCalls != 0 || tokenCalls != 0 || len(deleteAuth) != 0 {
				t.Fatalf("server called on usage error: list=%d token=%d deleteAuth=%v", listCalls, tokenCalls, deleteAuth)
			}
			if _, _, present := h.store.snapshot(); !present {
				t.Fatal("local credentials cleared on usage error")
			}
		})
	}
}

func TestDevicesRejectsUnknownSubcommand(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "delete", testSessionID, "--endpoint", h.server.URL)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if !strings.Contains(h.stderr.String(), "unknown devices subcommand") {
		t.Fatalf("stderr = %q, want unknown subcommand error", h.stderr.String())
	}
	listCalls, tokenCalls, _, _, deleteAuth := apiServer.snapshot()
	if listCalls != 0 || tokenCalls != 0 || len(deleteAuth) != 0 {
		t.Fatalf("server called on unknown subcommand: list=%d token=%d deleteAuth=%v", listCalls, tokenCalls, deleteAuth)
	}
}

func TestDevicesRequiresStoredCredentials(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "list", args: []string{"devices"}},
		{name: "revoke", args: []string{"devices", "revoke", testSessionID2}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			apiServer := newFakeSessionsAPI(testSessionID)
			h := newHarness(t, apiServer.handler())
			args := append(append([]string(nil), tt.args...), "--endpoint", h.server.URL)

			code := h.run(args...)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
			}
			stderr := h.stderr.String()
			for _, want := range []string{"not logged in", "jitguard login"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
				}
			}
			listCalls, tokenCalls, _, _, deleteAuth := apiServer.snapshot()
			if listCalls != 0 || tokenCalls != 0 || len(deleteAuth) != 0 {
				t.Fatalf("server called without credentials: list=%d token=%d deleteAuth=%v", listCalls, tokenCalls, deleteAuth)
			}
			if h.stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", h.stdout.String())
			}
		})
	}
}

func TestDevicesWithUnrefreshableSessionPrintsReloginInstruction(t *testing.T) {
	cases := []struct {
		name        string
		rejectCode  int
		refreshCode api.ErrorCode
		detail      string
	}{
		{
			name:        "expired session",
			rejectCode:  http.StatusForbidden,
			refreshCode: "expired_token",
			detail:      "The enrolment code has expired. Run jitguard login again.",
		},
		{
			name:        "revoked session",
			rejectCode:  http.StatusForbidden,
			refreshCode: "invalid_grant",
			detail:      "The device code or refresh token is invalid.",
		},
		{
			name:        "authorizer 401",
			rejectCode:  http.StatusUnauthorized,
			refreshCode: "invalid_grant",
			detail:      "The device code or refresh token is invalid.",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			apiServer := newFakeSessionsAPI(testSessionID)
			apiServer.authRejectionStatus = tt.rejectCode
			apiServer.tokenForceStatus = http.StatusBadRequest
			apiServer.tokenForceCode = tt.refreshCode
			apiServer.tokenForceDetail = tt.detail
			h := newHarness(t, apiServer.handler())
			seedCredentials(t, h, testSessionID, staleAccessToken)

			code := h.run("devices", "--endpoint", h.server.URL)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
			}
			stderr := h.stderr.String()
			for _, want := range []string{"expired or was revoked", "jitguard login", tt.detail} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
				}
			}
			listCalls, tokenCalls, _, _, _ := apiServer.snapshot()
			if listCalls != 1 || tokenCalls != 1 {
				t.Fatalf("list calls = %d, token calls = %d, want 1 and 1", listCalls, tokenCalls)
			}
			if strings.Contains(stderr, testAccess) || strings.Contains(stderr, testRefresh) || strings.Contains(stderr, staleAccessToken) {
				t.Fatalf("token leaked in error: %q", stderr)
			}
		})
	}
}

func TestDevicesRevokeWithUnrefreshableSessionPrintsReloginInstruction(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, staleAccessToken)

	code := h.run("devices", "revoke", testSessionID2, "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "expired or was revoked") || !strings.Contains(stderr, "jitguard login") {
		t.Fatalf("stderr = %q, want clear re-login instruction", stderr)
	}
	_, _, deleted, _, _ := apiServer.snapshot()
	if len(deleted) != 0 {
		t.Fatalf("deleted sessions = %v, want none", deleted)
	}
	if _, _, present := h.store.snapshot(); !present {
		t.Fatal("local credentials cleared after unrefreshable revoke")
	}
}

func TestDevicesSurfacesRefreshFailureAsAPIError(t *testing.T) {
	apiServer := newFakeSessionsAPI(testSessionID)
	apiServer.tokenForceStatus = http.StatusInternalServerError
	apiServer.tokenForceCode = "internal_error"
	apiServer.tokenForceDetail = "The request could not be completed."
	h := newHarness(t, apiServer.handler())
	seedCredentials(t, h, testSessionID, staleAccessToken)

	code := h.run("devices", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "The request could not be completed.") {
		t.Fatalf("stderr = %q, want API error detail", stderr)
	}
	if strings.Contains(stderr, "expired or was revoked") || strings.Contains(stderr, "jitguard login") {
		t.Fatalf("stderr = %q, must not report non-session-ending refresh failure as expiry", stderr)
	}
	listCalls, tokenCalls, _, _, _ := apiServer.snapshot()
	if listCalls != 1 || tokenCalls != 1 {
		t.Fatalf("list calls = %d, token calls = %d, want 1 and 1", listCalls, tokenCalls)
	}
}
