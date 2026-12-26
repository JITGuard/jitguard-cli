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

	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

const (
	ticket660SessionID2 = "session-2"
	ticket660SessionID3 = "session-3"
	ticket660StaleToken = "jgi_cli_at_stale-access-token"
)

type ticket660FakeSessionsAPI struct {
	mu sync.Mutex

	sessions            []map[string]any
	expectedAccess      string
	authRejectionStatus int
	deleteStatus        map[string]int
	deleteDetail        map[string]string

	listForceStatus int
	listForceCode   string
	listForceDetail string

	tokenForceStatus int
	tokenForceCode   string
	tokenForceDetail string

	deleted            []string
	listCalls          int
	tokenCalls         int
	listAuthHeaders    []string
	deleteAuthHeaders  []string
	tokenRequestBodies []map[string]any
}

func newTicket660FakeSessionsAPI(currentSessionID string) *ticket660FakeSessionsAPI {
	return &ticket660FakeSessionsAPI{
		sessions: []map[string]any{
			{
				"sessionId":   testSessionID,
				"deviceLabel": "laptop-1",
				"platform":    "linux/amd64",
				"cliVersion":  testVersion,
				"status":      "active",
				"createdAt":   "2026-12-01T10:00:00.000Z",
				"lastUsedAt":  "2026-12-01T10:10:00.000Z",
				"current":     currentSessionID == testSessionID,
			},
			{
				"sessionId":   ticket660SessionID2,
				"deviceLabel": "workstation",
				"platform":    "darwin/arm64",
				"cliVersion":  testVersion,
				"status":      "active",
				"createdAt":   "2026-11-20T08:00:00.000Z",
				"lastUsedAt":  "2026-11-25T17:30:00.000Z",
				"current":     currentSessionID == ticket660SessionID2,
			},
			{
				"sessionId":   ticket660SessionID3,
				"deviceLabel": "old-server",
				"platform":    "linux/arm64",
				"cliVersion":  "0.0.9",
				"status":      "revoked",
				"createdAt":   "2026-10-01T09:00:00.000Z",
				"lastUsedAt":  "2026-10-02T09:30:00.000Z",
				"current":     currentSessionID == ticket660SessionID3,
				"revokedAt":   "2026-10-03T12:00:00.000Z",
			},
		},
		expectedAccess:      testAccess,
		authRejectionStatus: http.StatusForbidden,
		deleteStatus:        map[string]int{},
		deleteDetail:        map[string]string{},
		tokenForceStatus:    http.StatusBadRequest,
		tokenForceCode:      "invalid_grant",
		tokenForceDetail:    "The refresh token is invalid or revoked.",
	}
}

func (s *ticket660FakeSessionsAPI) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := map[string]string{
			"X-JitGuard-CLI-Latest-Version":  testVersion,
			"X-JitGuard-CLI-Minimum-Version": testVersion,
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/sessions":
			auth := r.Header.Get("Authorization")
			s.mu.Lock()
			s.listCalls++
			s.listAuthHeaders = append(s.listAuthHeaders, auth)
			forceStatus := s.listForceStatus
			forceCode := s.listForceCode
			forceDetail := s.listForceDetail
			expected := s.expectedAccess
			rejectionStatus := s.authRejectionStatus
			sessions := append([]map[string]any(nil), s.sessions...)
			s.mu.Unlock()
			if forceStatus != 0 {
				writeProblem(w, forceStatus, forceCode, forceDetail)
				return
			}
			if auth != "Bearer "+expected {
				writeProblem(w, rejectionStatus, "forbidden", "The CLI session token is invalid, expired or revoked")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions}, headers)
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
				if session["sessionId"] == sessionID {
					known = true
					break
				}
			}
			s.mu.Unlock()
			if auth != "Bearer "+expected {
				writeProblem(w, rejectionStatus, "forbidden", "The CLI session token is invalid, expired or revoked")
				return
			}
			if overrideStatus != 0 {
				writeProblem(w, overrideStatus, "request_failed", overrideDetail)
				return
			}
			if !known {
				writeProblem(w, http.StatusNotFound, "not_found", "Session not found")
				return
			}
			s.mu.Lock()
			s.deleted = append(s.deleted, sessionID)
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        true,
				"sessionId": sessionID,
				"status":    "revoked",
			}, headers)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/auth/token":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.mu.Lock()
			s.tokenCalls++
			s.tokenRequestBodies = append(s.tokenRequestBodies, body)
			status := s.tokenForceStatus
			code := s.tokenForceCode
			detail := s.tokenForceDetail
			s.mu.Unlock()
			if status != 0 {
				writeProblem(w, status, code, detail)
				return
			}
			writeJSON(w, http.StatusOK, tokenBody(testSessionID), headers)
		default:
			http.NotFound(w, r)
		}
	})
}

func (s *ticket660FakeSessionsAPI) snapshot() (listCalls, tokenCalls int, deleted []string, listAuth, deleteAuth []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listCalls, s.tokenCalls, append([]string(nil), s.deleted...), append([]string(nil), s.listAuthHeaders...), append([]string(nil), s.deleteAuthHeaders...)
}

func seedTicket660Credentials(t *testing.T, h *harness, sessionID, accessToken string) credstore.Credentials {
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

func TestTicket660LogoutClearsLocalCredentialsAndWarnsWhenServerUnreachableOrErrors(t *testing.T) {
	t.Run("unreachable", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, testAccess)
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
	})

	t.Run("server error", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		apiServer.deleteStatus[testSessionID] = http.StatusInternalServerError
		apiServer.deleteDetail[testSessionID] = "The service could not complete the request."
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, testAccess)

		code := h.run("logout", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
		}
		if _, _, present := h.store.snapshot(); present {
			t.Fatal("credentials still present after server-error logout")
		}
		stderr := h.stderr.String()
		for _, want := range []string{"server-side revocation could not be confirmed", testSessionID, "Slack", "console"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
			}
		}
	})
}

func ticket660LineContaining(output, substring string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, substring) {
			return line
		}
	}
	return ""
}

func TestTicket660DevicesListsOwnSessionsAndMarksCurrent(t *testing.T) {
	apiServer := newTicket660FakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedTicket660Credentials(t, h, testSessionID, testAccess)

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
		testSessionID, "laptop-1", "linux/amd64", testVersion, "2026-12-01T10:00:00.000Z", "2026-12-01T10:10:00.000Z",
		ticket660SessionID2, "workstation", "darwin/arm64", "2026-11-20T08:00:00.000Z", "2026-11-25T17:30:00.000Z",
		ticket660SessionID3, "old-server", "linux/arm64", "0.0.9", "2026-10-01T09:00:00.000Z", "2026-10-02T09:30:00.000Z",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	currentLine := ticket660LineContaining(stdout, testSessionID+" ")
	if currentLine == "" {
		currentLine = ticket660LineContaining(stdout, testSessionID)
	}
	if !strings.Contains(currentLine, "current") {
		t.Fatalf("current session line = %q, want it marked current\nstdout=%q", currentLine, stdout)
	}
	for _, id := range []string{ticket660SessionID2, ticket660SessionID3} {
		line := ticket660LineContaining(stdout, id)
		if strings.Contains(line, "current") {
			t.Fatalf("non-current session line = %q, must not be marked current", line)
		}
	}
	if !strings.Contains(ticket660LineContaining(stdout, ticket660SessionID3), "revoked") {
		t.Fatalf("stdout = %q, want revoked status shown", stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	if strings.Contains(stdout, testAccess) || strings.Contains(stdout, testRefresh) {
		t.Fatalf("token leaked in devices output: %q", stdout)
	}
}

func TestTicket660DevicesJSONReturnsStructuredSessions(t *testing.T) {
	apiServer := newTicket660FakeSessionsAPI(testSessionID)
	for _, session := range apiServer.sessions {
		session["current"] = false
	}
	h := newHarness(t, apiServer.handler())
	seedTicket660Credentials(t, h, testSessionID, testAccess)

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
	var payload struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(h.stdout.Bytes(), &payload); err != nil {
		t.Fatalf("devices --json stdout = %q: %v", h.stdout.String(), err)
	}
	if len(payload.Sessions) != 3 {
		t.Fatalf("sessions = %d, want 3: %v", len(payload.Sessions), payload.Sessions)
	}
	byID := map[string]map[string]any{}
	for _, session := range payload.Sessions {
		id, _ := session["sessionId"].(string)
		byID[id] = session
	}
	first := byID[testSessionID]
	wantFirst := map[string]any{
		"sessionId":   testSessionID,
		"deviceLabel": "laptop-1",
		"platform":    "linux/amd64",
		"cliVersion":  testVersion,
		"status":      "active",
		"createdAt":   "2026-12-01T10:00:00.000Z",
		"lastUsedAt":  "2026-12-01T10:10:00.000Z",
		"current":     true,
	}
	if !reflect.DeepEqual(first, wantFirst) {
		t.Fatalf("first session = %v, want %v", first, wantFirst)
	}
	second := byID[ticket660SessionID2]
	if second == nil || second["current"] != false || second["deviceLabel"] != "workstation" || second["platform"] != "darwin/arm64" {
		t.Fatalf("second session = %v", second)
	}
	if _, hasRevokedAt := second["revokedAt"]; hasRevokedAt {
		t.Fatalf("active session unexpectedly has revokedAt: %v", second)
	}
	third := byID[ticket660SessionID3]
	if third == nil || third["status"] != "revoked" || third["revokedAt"] != "2026-10-03T12:00:00.000Z" || third["current"] != false {
		t.Fatalf("third session = %v", third)
	}
}

func TestTicket660DevicesRevokeOwnSessionKeepsLocalCredentials(t *testing.T) {
	apiServer := newTicket660FakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedTicket660Credentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "revoke", ticket660SessionID2, "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	_, _, deleted, _, deleteAuth := apiServer.snapshot()
	if len(deleted) != 1 || deleted[0] != ticket660SessionID2 {
		t.Fatalf("deleted sessions = %v, want [%s]", deleted, ticket660SessionID2)
	}
	if len(deleteAuth) != 1 || deleteAuth[0] != "Bearer "+testAccess {
		t.Fatalf("delete Authorization headers = %v, want Bearer access token", deleteAuth)
	}
	credentials, _, present := h.store.snapshot()
	if !present || credentials.SessionID != testSessionID {
		t.Fatalf("stored credentials present=%v session=%q, want own credentials kept", present, credentials.SessionID)
	}
	if !strings.Contains(h.stdout.String(), "Revoked") || !strings.Contains(h.stdout.String(), ticket660SessionID2) {
		t.Fatalf("stdout = %q, want revoked session message", h.stdout.String())
	}
	if strings.Contains(h.stdout.String(), "signed out") || strings.Contains(h.stdout.String(), "cleared") {
		t.Fatalf("stdout = %q, must not claim local sign-out for another session", h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestTicket660DevicesRevokeCurrentSessionClearsLocalCredentials(t *testing.T) {
	apiServer := newTicket660FakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedTicket660Credentials(t, h, testSessionID, testAccess)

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

func TestTicket660DevicesRevokeJSONReportsStructuredResult(t *testing.T) {
	apiServer := newTicket660FakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedTicket660Credentials(t, h, testSessionID, testAccess)

	code := h.run("devices", "--json", "revoke", testSessionID, "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if _, _, present := h.store.snapshot(); present {
		t.Fatal("local credentials still present after revoking the current session")
	}
	var event map[string]any
	if err := json.Unmarshal(h.stdout.Bytes(), &event); err != nil {
		t.Fatalf("devices revoke --json stdout = %q: %v", h.stdout.String(), err)
	}
	if event["event"] != "session_revoked" || event["sessionId"] != testSessionID || event["current"] != true || event["localCredentialsCleared"] != true {
		t.Fatalf("revoke JSON event = %v", event)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	if strings.Contains(h.stdout.String(), testAccess) || strings.Contains(h.stdout.String(), testRefresh) {
		t.Fatalf("token leaked in revoke JSON: %q", h.stdout.String())
	}
}

func TestTicket660DevicesRevokeUnknownOrUnauthorisedSessionFailsClearly(t *testing.T) {
	t.Run("unknown id", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, testAccess)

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
		if _, _, deleted, _, _ := apiServer.snapshot(); len(deleted) != 0 {
			t.Fatalf("deleted sessions = %v, want none", deleted)
		}
		if _, _, present := h.store.snapshot(); !present {
			t.Fatal("local credentials cleared after failed revoke")
		}
		if strings.Contains(stderr, testAccess) || strings.Contains(stderr, testRefresh) {
			t.Fatalf("token leaked in error: %q", stderr)
		}
	})

	t.Run("unauthorised id", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		apiServer.deleteStatus["session-other-user"] = http.StatusNotFound
		apiServer.deleteDetail["session-other-user"] = "Session not found"
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, testAccess)

		code := h.run("devices", "revoke", "session-other-user", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "session-other-user") || (!strings.Contains(stderr, "not found") && !strings.Contains(stderr, "does not belong")) {
			t.Fatalf("stderr = %q, want clear unknown/not-owned error", stderr)
		}
		if _, _, present := h.store.snapshot(); !present {
			t.Fatal("local credentials cleared after unauthorised revoke")
		}
	})
}

func TestTicket660DevicesRevokeUsageErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing id", args: []string{"devices", "revoke"}, want: "requires a session id"},
		{name: "blank id", args: []string{"devices", "revoke", "  "}, want: "requires a session id"},
		{name: "too many ids", args: []string{"devices", "revoke", testSessionID, ticket660SessionID2}, want: "exactly one session id"},
		{name: "unknown subcommand", args: []string{"devices", "delete", testSessionID}, want: "unknown devices subcommand"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			apiServer := newTicket660FakeSessionsAPI(testSessionID)
			h := newHarness(t, apiServer.handler())
			seedTicket660Credentials(t, h, testSessionID, testAccess)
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

func TestTicket660DevicesRequiresStoredCredentials(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "list", args: []string{"devices"}},
		{name: "revoke", args: []string{"devices", "revoke", ticket660SessionID2}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			apiServer := newTicket660FakeSessionsAPI(testSessionID)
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

func TestTicket660DevicesWithUnrefreshableSessionPrintsReloginInstruction(t *testing.T) {
	cases := []struct {
		name       string
		rejectCode int
		detail     string
	}{
		{name: "expired session", rejectCode: http.StatusForbidden, detail: "The refresh token has expired."},
		{name: "revoked session", rejectCode: http.StatusForbidden, detail: "The refresh token was revoked."},
		{name: "authorizer 401", rejectCode: http.StatusUnauthorized, detail: "The CLI session was revoked."},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			apiServer := newTicket660FakeSessionsAPI(testSessionID)
			apiServer.authRejectionStatus = tt.rejectCode
			apiServer.tokenForceStatus = http.StatusBadRequest
			apiServer.tokenForceCode = "invalid_grant"
			apiServer.tokenForceDetail = tt.detail
			h := newHarness(t, apiServer.handler())
			seedTicket660Credentials(t, h, testSessionID, ticket660StaleToken)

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
			if strings.Contains(stderr, testAccess) || strings.Contains(stderr, testRefresh) || strings.Contains(stderr, ticket660StaleToken) {
				t.Fatalf("token leaked in error: %q", stderr)
			}
		})
	}

	t.Run("revoke command", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		apiServer.tokenForceDetail = "The refresh token was revoked."
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, ticket660StaleToken)

		code := h.run("devices", "revoke", ticket660SessionID2, "--endpoint", h.server.URL)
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
	})
}

func TestTicket660LogoutJSONReportsStructuredEvent(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, testAccess)

		code := h.run("logout", "--json", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
		}
		var event map[string]any
		if err := json.Unmarshal(h.stdout.Bytes(), &event); err != nil {
			t.Fatalf("logout --json stdout = %q: %v", h.stdout.String(), err)
		}
		if event["event"] != "logged_out" || event["sessionId"] != testSessionID || event["serverRevoked"] != true || event["localCredentialsCleared"] != true {
			t.Fatalf("logout JSON event = %v", event)
		}
		if h.stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want empty", h.stderr.String())
		}
		if _, _, present := h.store.snapshot(); present {
			t.Fatal("credentials still present after logout --json")
		}
	})

	t.Run("server unreachable keeps stdout valid JSON", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, testAccess)
		h.server.Close()

		code := h.run("logout", "--json", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
		}
		var event map[string]any
		if err := json.Unmarshal(h.stdout.Bytes(), &event); err != nil {
			t.Fatalf("logout --json stdout = %q: %v", h.stdout.String(), err)
		}
		if event["event"] != "logged_out" || event["sessionId"] != testSessionID || event["serverRevoked"] != false || event["localCredentialsCleared"] != true {
			t.Fatalf("logout JSON event = %v", event)
		}
		if !strings.Contains(h.stderr.String(), "server-side revocation could not be confirmed") {
			t.Fatalf("stderr = %q, want non-confirmation warning", h.stderr.String())
		}
		if _, _, present := h.store.snapshot(); present {
			t.Fatal("credentials still present after unreachable logout --json")
		}
	})
}

func TestTicket660LogoutWithoutStoredSessionIsGraceful(t *testing.T) {
	apiServer := newTicket660FakeSessionsAPI(testSessionID)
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

func TestTicket660LogoutWhenStoredSessionIsAlreadyInvalidIsGraceful(t *testing.T) {
	t.Run("expired or revoked token", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, ticket660StaleToken)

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

	t.Run("session no longer exists", func(t *testing.T) {
		apiServer := newTicket660FakeSessionsAPI(testSessionID)
		apiServer.deleteStatus[testSessionID] = http.StatusNotFound
		apiServer.deleteDetail[testSessionID] = "Session not found"
		h := newHarness(t, apiServer.handler())
		seedTicket660Credentials(t, h, testSessionID, testAccess)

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
	})
}

func TestTicket660LogoutRevokesCurrentSessionAndClearsCredentials(t *testing.T) {
	apiServer := newTicket660FakeSessionsAPI(testSessionID)
	h := newHarness(t, apiServer.handler())
	seedTicket660Credentials(t, h, testSessionID, testAccess)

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
