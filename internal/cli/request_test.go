package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
	"github.com/JITGuard/jitguard-cli/internal/tui"
)

const (
	requestAccountID   = "267047063437"
	requestAccountName = "the_wilmotts"
	requestPSARN       = "arn:aws:sso:::permissionSet/ssoins-test/ps-admin"
	requestPSName      = "JitGuard-Admin"
	requestAccessID    = "AR#01J8ZINTERACTION00000001"
	requestMaxDuration = 172800
)

type createCall struct {
	Key  string
	Body []byte
}

type detailCall struct {
	ID   string
	Wait string
}

type requestAPI struct {
	t *testing.T

	mu          sync.Mutex
	options     []map[string]any
	activeItems []map[string]any

	optionsHandler func(w http.ResponseWriter, r *http.Request)
	createHandler  func(index int, w http.ResponseWriter, r *http.Request, call createCall)
	detailHandler  func(index int, w http.ResponseWriter, r *http.Request, call detailCall)

	createCalls []createCall
	detailCalls []detailCall
	optionCalls int
	activeCalls int
	unexpected  []string

	activeStatus int
}

func newRequestAPI() *requestAPI {
	return &requestAPI{
		options: []map[string]any{
			optionRow(requestAccountID, requestAccountName, requestPSARN, requestPSName, requestMaxDuration, false),
		},
	}
}

func optionRow(accountID, accountName, psARN, psName string, maxSeconds int, reasonRequired bool) map[string]any {
	return map[string]any{
		"accountId":          accountID,
		"accountName":        accountName,
		"permissionSetArn":   psARN,
		"permissionSetName":  psName,
		"maxDurationSeconds": maxSeconds,
		"reasonRequired":     reasonRequired,
	}
}

func requestDetailBody(id, displayState string) map[string]any {
	state := displayState
	switch displayState {
	case "granted":
		state = "approved"
	case "denied", "rejected", "failed", "expired":
		state = displayState
	}
	var promotion any
	if displayState == "granted" {
		promotion = map[string]any{
			"promotionId": "promo-1",
			"status":      "active",
			"startedAt":   "2026-12-01T10:00:05.000Z",
			"expiresAt":   "2026-12-01T12:00:05.000Z",
		}
	}
	return map[string]any{
		"accessRequestId":   id,
		"requesterEmail":    "cli-user@test.com",
		"promotedEmail":     "cli-user@test.com",
		"accountId":         requestAccountID,
		"accountName":       requestAccountName,
		"permissionSetArn":  requestPSARN,
		"permissionSetName": requestPSName,
		"requestedAt":       "2026-12-01T10:00:00.000Z",
		"durationSeconds":   7200,
		"reason":            "incident response",
		"state":             state,
		"displayState":      displayState,
		"promotion":         promotion,
		"updatedAt":         "2026-12-01T10:00:05.000Z",
	}
}

func apiHeaders() map[string]string {
	return map[string]string{
		"X-JitGuard-CLI-Latest-Version":  testVersion,
		"X-JitGuard-CLI-Minimum-Version": testVersion,
	}
}

func (a *requestAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/api/v1/cli/request-options":
		a.mu.Lock()
		a.optionCalls++
		options := append([]map[string]any(nil), a.options...)
		handler := a.optionsHandler
		a.mu.Unlock()
		if handler != nil {
			handler(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"options": options}, apiHeaders())
	case r.Method == http.MethodPost && path == "/api/v1/cli/requests":
		body, err := io.ReadAll(r.Body)
		if err != nil {
			a.t.Errorf("read request body: %v", err)
		}
		call := createCall{Key: r.Header.Get("Idempotency-Key"), Body: body}
		a.mu.Lock()
		index := len(a.createCalls)
		a.createCalls = append(a.createCalls, call)
		handler := a.createHandler
		a.mu.Unlock()
		if handler != nil {
			handler(index, w, r, call)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"accessRequestId": requestAccessID,
			"state":           "accepted",
		}, apiHeaders())
	case r.Method == http.MethodGet && path == "/api/v1/cli/requests":
		a.mu.Lock()
		a.activeCalls++
		items := append([]map[string]any(nil), a.activeItems...)
		status := a.activeStatus
		a.mu.Unlock()
		if r.URL.Query().Get("status") != "active" {
			a.recordUnexpected(r)
			http.NotFound(w, r)
			return
		}
		if status != 0 {
			if status == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "1")
			}
			writeProblem(w, status, "list_failed", "active promotions unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "nextCursor": nil}, apiHeaders())
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v1/cli/requests/"):
		call := detailCall{ID: strings.TrimPrefix(path, "/api/v1/cli/requests/"), Wait: r.URL.Query().Get("waitSeconds")}
		a.mu.Lock()
		index := len(a.detailCalls)
		a.detailCalls = append(a.detailCalls, call)
		handler := a.detailHandler
		a.mu.Unlock()
		if handler != nil {
			handler(index, w, r, call)
			return
		}
		writeJSON(w, http.StatusOK, requestDetailBody(call.ID, "granted"), apiHeaders())
	default:
		a.recordUnexpected(r)
		http.NotFound(w, r)
	}
}

func (a *requestAPI) recordUnexpected(r *http.Request) {
	a.mu.Lock()
	a.unexpected = append(a.unexpected, r.Method+" "+r.URL.Path)
	a.mu.Unlock()
}

func seedRequestCredentials(t *testing.T, h *harness) {
	t.Helper()
	endpoint := h.server.URL + "/api/v1/cli"
	if err := h.store.Save(context.Background(), credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            testSessionID,
		AccessToken:          testAccess,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: fixedNow.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("seed credentials: %v", err)
	}
}

func newRequestHarness(t *testing.T, fixture *requestAPI) *harness {
	t.Helper()
	fixture.t = t
	h := newHarness(t, fixture)
	seedRequestCredentials(t, h)
	return h
}

func decodeCreateBody(t *testing.T, call createCall) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		t.Fatalf("create body is not JSON: %q: %v", call.Body, err)
	}
	return body
}

func (a *requestAPI) snapshot() (creates []createCall, details []detailCall, optionCalls, activeCalls int, unexpected []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]createCall(nil), a.createCalls...),
		append([]detailCall(nil), a.detailCalls...),
		a.optionCalls, a.activeCalls, append([]string(nil), a.unexpected...)
}

func grantAllDetails(a *requestAPI) {
	a.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		writeJSON(w, http.StatusOK, requestDetailBody(call.ID, "granted"), apiHeaders())
	}
}

func TestRequestShorthandSubmitsAndReportsGranted(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	creates, details, optionCalls, _, unexpected := fixture.snapshot()
	if len(unexpected) != 0 {
		t.Fatalf("unexpected requests: %v", unexpected)
	}
	if optionCalls != 1 || len(creates) != 1 || len(details) != 1 {
		t.Fatalf("calls: options=%d create=%d detail=%d, want 1 each", optionCalls, len(creates), len(details))
	}
	if creates[0].Key == "" || len(creates[0].Key) > 256 {
		t.Fatalf("Idempotency-Key = %q, want 1-256 characters", creates[0].Key)
	}
	body := decodeCreateBody(t, creates[0])
	if body["accountId"] != requestAccountID || body["permissionSetArn"] != requestPSARN {
		t.Fatalf("create body = %v", body)
	}
	if body["durationSeconds"] != float64(7200) {
		t.Fatalf("durationSeconds = %v, want 7200", body["durationSeconds"])
	}
	if _, present := body["reason"]; present {
		t.Fatalf("body included absent reason: %v", body)
	}
	if details[0].ID != requestAccessID || details[0].Wait != "" {
		t.Fatalf("detail call = %+v, want immediate GET without waitSeconds", details[0])
	}
	stdout := h.stdout.String()
	for _, want := range []string{requestAccessID, "granted", requestAccountName, requestPSName} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestRequestLongFormWithReasonAndJSON(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)

	code := h.run("request", requestAccountID, requestPSName, "90m", "--reason", "incident response", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1", len(creates))
	}
	body := decodeCreateBody(t, creates[0])
	if body["durationSeconds"] != float64(5400) {
		t.Fatalf("durationSeconds = %v, want 5400", body["durationSeconds"])
	}
	if body["reason"] != "incident response" {
		t.Fatalf("reason = %v, want incident response", body["reason"])
	}
	lines := nonEmptyLines(h.stdout.String())
	if len(lines) != 1 {
		t.Fatalf("stdout lines = %v, want one JSON document", lines)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &out); err != nil {
		t.Fatalf("stdout is not JSON: %q: %v", lines[0], err)
	}
	if out["accessRequestId"] != requestAccessID {
		t.Fatalf("JSON accessRequestId = %v", out["accessRequestId"])
	}
	if out["displayState"] != "granted" || out["state"] != "approved" {
		t.Fatalf("JSON state fields = %v", out)
	}
	if out["accountId"] != requestAccountID || out["permissionSetName"] != requestPSName || out["durationSeconds"] != float64(7200) {
		t.Fatalf("JSON request fields = %v", out)
	}
	if out["pending"] != false {
		t.Fatalf("JSON pending = %v, want false", out["pending"])
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestRequestResolvesAccountAndPermissionSetForms(t *testing.T) {
	cases := []struct {
		name     string
		account  string
		ps       string
		wantAcct string
		wantPS   string
	}{
		{name: "account exact ID", account: requestAccountID, ps: requestPSName, wantAcct: requestAccountID, wantPS: requestPSARN},
		{name: "account exact name case-insensitive", account: "THE_WILMOTTS", ps: requestPSName, wantAcct: requestAccountID, wantPS: requestPSARN},
		{name: "account unique name prefix", account: "the_w", ps: requestPSName, wantAcct: requestAccountID, wantPS: requestPSARN},
		{name: "permission set exact ARN", account: requestAccountName, ps: requestPSARN, wantAcct: requestAccountID, wantPS: requestPSARN},
		{name: "permission set name case-insensitive", account: requestAccountName, ps: "jitguard-admin", wantAcct: requestAccountID, wantPS: requestPSARN},
		{name: "permission set unique prefix", account: requestAccountName, ps: "JitGuard-Ad", wantAcct: requestAccountID, wantPS: requestPSARN},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			fixture := newRequestAPI()
			fixture.options = []map[string]any{
				optionRow(requestAccountID, requestAccountName, requestPSARN, requestPSName, requestMaxDuration, false),
			}
			grantAllDetails(fixture)
			h := newRequestHarness(t, fixture)
			code := h.run(tt.account, tt.ps, "2", "--endpoint", h.server.URL)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
			}
			creates, _, _, _, _ := fixture.snapshot()
			if len(creates) != 1 {
				t.Fatalf("create calls = %d, want 1", len(creates))
			}
			body := decodeCreateBody(t, creates[0])
			if body["accountId"] != tt.wantAcct || body["permissionSetArn"] != tt.wantPS {
				t.Fatalf("body = %v, want account %s ps %s", body, tt.wantAcct, tt.wantPS)
			}
		})
	}
}

func TestRequestAccountAmbiguityListsCandidateIDs(t *testing.T) {
	fixture := newRequestAPI()
	fixture.options = []map[string]any{
		optionRow("111111111111", "Production", requestPSARN, requestPSName, requestMaxDuration, false),
		optionRow("222222222222", "Preprod", requestPSARN, requestPSName, requestMaxDuration, false),
	}
	h := newRequestHarness(t, fixture)
	code := h.run("Pr", requestPSName, "2h", "--endpoint", h.server.URL)
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero")
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 0 {
		t.Fatalf("POST called on ambiguous account: %d calls", len(creates))
	}
	stderr := h.stderr.String()
	for _, want := range []string{"ambiguous", "111111111111", "222222222222"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
}

func TestRequestPermissionSetAmbiguityAndEligibilityErrors(t *testing.T) {
	t.Run("ambiguous permission set lists candidates", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.options = []map[string]any{
			optionRow(requestAccountID, requestAccountName, requestPSARN, "JitGuard-Admin", requestMaxDuration, false),
			optionRow(requestAccountID, requestAccountName, "arn:aws:sso:::permissionSet/ssoins-test/ps-audit", "JitGuard-Audit", requestMaxDuration, false),
		}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountName, "JitGuard-A", "2h", "--endpoint", h.server.URL)
		if code == 0 {
			t.Fatalf("exit code = 0, want non-zero")
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 0 {
			t.Fatalf("POST called on ambiguous permission set")
		}
		stderr := h.stderr.String()
		for _, want := range []string{"ambiguous", "JitGuard-Admin", "JitGuard-Audit", requestPSARN} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		}
	})

	t.Run("not eligible", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.options = []map[string]any{
			optionRow(requestAccountID, requestAccountName, requestPSARN, "JitGuard-Admin", requestMaxDuration, false),
		}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountName, "Billing", "2h", "--endpoint", h.server.URL)
		if code == 0 {
			t.Fatalf("exit code = 0, want non-zero")
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 0 {
			t.Fatalf("POST called for ineligible pair")
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "not eligible") {
			t.Fatalf("stderr = %q, want not eligible error", stderr)
		}
		if strings.Contains(stderr, "already active") {
			t.Fatalf("stderr = %q, should not claim already active", stderr)
		}
	})

	t.Run("already active via active list fallback", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.options = []map[string]any{
			optionRow(requestAccountID, requestAccountName, "arn:aws:sso:::permissionSet/ssoins-test/ps-viewer", "JitGuard-Viewer", requestMaxDuration, false),
		}
		fixture.activeItems = []map[string]any{{
			"accessRequestId":   "AR#active1",
			"accountId":         requestAccountID,
			"accountName":       requestAccountName,
			"permissionSetArn":  requestPSARN,
			"permissionSetName": requestPSName,
			"displayState":      "granted",
			"state":             "approved",
			"promotion":         map[string]any{"promotionId": "promo-active", "status": "active", "startedAt": "2026-12-01T10:00:00.000Z"},
		}}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountName, requestPSName, "2h", "--endpoint", h.server.URL)
		if code == 0 {
			t.Fatalf("exit code = 0, want non-zero")
		}
		creates, _, _, activeCalls, _ := fixture.snapshot()
		if len(creates) != 0 {
			t.Fatalf("POST called for already-active pair")
		}
		if activeCalls == 0 {
			t.Fatalf("active promotions were not checked")
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "already active") || strings.Contains(stderr, "not eligible") {
			t.Fatalf("stderr = %q, want distinct already active error", stderr)
		}
	})

	t.Run("already active returned by submission", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
			writeProblem(w, http.StatusConflict, "pair_already_active", "An active promotion already exists for this account and permission set.")
		}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountName, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "already active") {
			t.Fatalf("stderr = %q, want already active", h.stderr.String())
		}
	})

	t.Run("not eligible returned by submission", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
			writeProblem(w, http.StatusUnprocessableEntity, "pair_not_eligible", "The account and permission set are not eligible for you to request.")
		}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountName, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "not eligible") || strings.Contains(stderr, "already active") {
			t.Fatalf("stderr = %q, want not eligible", stderr)
		}
	})
}

func TestRequestDurationParsing(t *testing.T) {
	valid := []struct {
		input string
		want  float64
	}{
		{input: "2", want: 7200},
		{input: "2h", want: 7200},
		{input: "2H", want: 7200},
		{input: "90m", want: 5400},
		{input: "1.5", want: 5400},
		{input: "1.5h", want: 5400},
		{input: "1800s", want: 1800},
		{input: "1h30m", want: 5400},
		{input: "0.5", want: 1800},
	}
	for _, tt := range valid {
		t.Run("valid "+tt.input, func(t *testing.T) {
			fixture := newRequestAPI()
			grantAllDetails(fixture)
			h := newRequestHarness(t, fixture)
			code := h.run(requestAccountID, requestPSName, tt.input, "--endpoint", h.server.URL)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
			}
			creates, _, _, _, _ := fixture.snapshot()
			if len(creates) != 1 {
				t.Fatalf("create calls = %d, want 1", len(creates))
			}
			if got := decodeCreateBody(t, creates[0])["durationSeconds"]; got != tt.want {
				t.Fatalf("durationSeconds = %v, want %v", got, tt.want)
			}
		})
	}
	invalid := []string{"abc", "", "0", "-1", "2x", "1.2.3h", "0.001h"}
	for _, input := range invalid {
		t.Run("invalid "+input, func(t *testing.T) {
			fixture := newRequestAPI()
			h := newRequestHarness(t, fixture)
			code := h.run(requestAccountID, requestPSName, input, "--endpoint", h.server.URL)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
			}
			creates, _, _, _, _ := fixture.snapshot()
			if len(creates) != 0 {
				t.Fatalf("POST called for invalid duration")
			}
			if !strings.Contains(h.stderr.String(), "invalid duration") {
				t.Fatalf("stderr = %q, want invalid duration", h.stderr.String())
			}
		})
	}
	t.Run("above pair maximum", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.options = []map[string]any{
			optionRow(requestAccountID, requestAccountName, requestPSARN, requestPSName, 3600, false),
		}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 0 {
			t.Fatalf("POST called above pair maximum")
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "exceeds") || !strings.Contains(stderr, "1 hour") {
			t.Fatalf("stderr = %q, want maximum duration error", stderr)
		}
	})
}

func TestRequestNonTTYIncompleteInputPrintsUsage(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "bare", args: nil},
		{name: "request only", args: []string{"request"}},
		{name: "request account only", args: []string{"request", requestAccountName}},
		{name: "request account and permission set", args: []string{"request", requestAccountName, requestPSName}},
		{name: "shorthand account only", args: []string{requestAccountName}},
		{name: "shorthand two positionals", args: []string{requestAccountName, requestPSName}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture := newRequestAPI()
			h := newRequestHarness(t, fixture)
			args := append(append([]string(nil), tt.args...), "--endpoint", h.server.URL)
			code := h.run(args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			_, _, optionCalls, _, _ := fixture.snapshot()
			if optionCalls != 0 {
				t.Fatalf("API called for incomplete non-TTY input")
			}
			stderr := h.stderr.String()
			if !strings.Contains(stderr, "Usage:") {
				t.Fatalf("stderr = %q, want usage", stderr)
			}
		})
	}
}

func TestRequestReservedSubcommandsTakePrecedenceOverShorthand(t *testing.T) {
	t.Run("reserved command wins", func(t *testing.T) {
		fixture := newRequestAPI()
		h := newRequestHarness(t, fixture)
		code := h.run("status", "--endpoint", h.server.URL)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		_, _, optionCalls, _, _ := fixture.snapshot()
		if optionCalls != 0 {
			t.Fatalf("reserved subcommand treated as shorthand for an account")
		}
		if !strings.Contains(h.stderr.String(), "unknown command") {
			t.Fatalf("stderr = %q, want unknown command", h.stderr.String())
		}
	})

	t.Run("account named like a subcommand is reachable via request long form", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.options = []map[string]any{
			optionRow("999999999999", "status", requestPSARN, requestPSName, requestMaxDuration, false),
		}
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		code := h.run("request", "status", requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 1 || decodeCreateBody(t, creates[0])["accountId"] != "999999999999" {
			t.Fatalf("create calls/body = %+v", creates)
		}
	})
}

func writeProblemWithHeaders(w http.ResponseWriter, status int, code, detail string, headers map[string]string) {
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	writeProblem(w, status, code, detail)
}

func TestRequestIdempotencyReusesKeyAndBodyOn503(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(index int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		if index == 0 {
			writeProblemWithHeaders(w, http.StatusServiceUnavailable, "publish_failed", "The access request could not be submitted. Retry the request.", map[string]string{"Retry-After": "2"})
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"accessRequestId": requestAccessID, "state": "accepted"}, apiHeaders())
	}
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 2 {
		t.Fatalf("create calls = %d, want 2", len(creates))
	}
	if creates[0].Key == "" || creates[0].Key != creates[1].Key {
		t.Fatalf("Idempotency-Keys = %q and %q, want same non-empty key", creates[0].Key, creates[1].Key)
	}
	if !bytes.Equal(creates[0].Body, creates[1].Body) {
		t.Fatalf("body bytes changed on retry: %q vs %q", creates[0].Body, creates[1].Body)
	}
	sleeps := h.sleeper.durations()
	if len(sleeps) != 1 || sleeps[0] != 2*time.Second {
		t.Fatalf("sleeps = %v, want [2s]", sleeps)
	}
}

func TestRequestIdempotencyReusesKeyAndBodyOnTimeout(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(index int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		if index == 0 {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("response writer cannot hijack")
				return
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Errorf("Hijack() error = %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"accessRequestId": requestAccessID, "state": "accepted"}, apiHeaders())
	}
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 2 {
		t.Fatalf("create calls = %d, want 2", len(creates))
	}
	if creates[0].Key == "" || creates[0].Key != creates[1].Key {
		t.Fatalf("Idempotency-Keys = %q and %q, want same key", creates[0].Key, creates[1].Key)
	}
	if !bytes.Equal(creates[0].Body, creates[1].Body) {
		t.Fatalf("body bytes changed on retry: %q vs %q", creates[0].Body, creates[1].Body)
	}
}

func TestRequestIdempotencyInProgressRetriesAfterRetryAfter(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(index int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		if index == 0 {
			writeProblemWithHeaders(w, http.StatusConflict, "idempotency_in_progress", "A request with this Idempotency-Key is still in progress. Retry shortly.", map[string]string{"Retry-After": "1"})
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"accessRequestId": requestAccessID, "state": "accepted"}, apiHeaders())
	}
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 2 || creates[0].Key != creates[1].Key || !bytes.Equal(creates[0].Body, creates[1].Body) {
		t.Fatalf("retry did not reuse key/body: %+v", creates)
	}
	sleeps := h.sleeper.durations()
	if len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("sleeps = %v, want [1s]", sleeps)
	}
}

func TestRequestIdempotencyConflictIsClientBugWithoutRetry(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		writeProblem(w, http.StatusConflict, "idempotency_conflict", "This Idempotency-Key was already used with a different request body.")
	}
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	creates, details, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1 (no retry)", len(creates))
	}
	if len(details) != 0 {
		t.Fatalf("detail called despite failed submit")
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "client bug") || !strings.Contains(stderr, "idempotency_conflict") {
		t.Fatalf("stderr = %q, want client bug conflict error", stderr)
	}
}

func TestRequestFreshIdempotencyKeyForNewRequest(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	for range 2 {
		code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 2 {
		t.Fatalf("create calls = %d, want 2", len(creates))
	}
	if creates[0].Key == "" || creates[1].Key == "" || creates[0].Key == creates[1].Key {
		t.Fatalf("Idempotency-Keys = %q and %q, want distinct non-empty keys", creates[0].Key, creates[1].Key)
	}
}

func TestRequestRateLimitingRetriesThenSucceedsOrFailsClearly(t *testing.T) {
	t.Run("retries after Retry-After", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.createHandler = func(index int, w http.ResponseWriter, _ *http.Request, _ createCall) {
			if index == 0 {
				writeProblemWithHeaders(w, http.StatusTooManyRequests, "rate_limited", "Too many requests.", map[string]string{"Retry-After": "3"})
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]any{"accessRequestId": requestAccessID, "state": "accepted"}, apiHeaders())
		}
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 2 || creates[0].Key != creates[1].Key || !bytes.Equal(creates[0].Body, creates[1].Body) {
			t.Fatalf("rate-limit retry did not reuse key/body: %+v", creates)
		}
		if sleeps := h.sleeper.durations(); len(sleeps) != 1 || sleeps[0] != 3*time.Second {
			t.Fatalf("sleeps = %v, want [3s]", sleeps)
		}
	})

	t.Run("exhausted retries fails clearly", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
			writeProblemWithHeaders(w, http.StatusTooManyRequests, "rate_limited", "Too many requests.", map[string]string{"Retry-After": "3"})
		}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 4 {
			t.Fatalf("create calls = %d, want 4 bounded attempts", len(creates))
		}
		stderr := h.stderr.String()
		if !strings.Contains(strings.ToLower(stderr), "rate limiting") {
			t.Fatalf("stderr = %q, want rate limiting message", stderr)
		}
	})
}

func TestRequestUpgradeRequiredExits4(t *testing.T) {
	t.Run("on options", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.optionsHandler = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("X-JitGuard-CLI-Latest-Version", "1.2.0")
			w.Header().Set("X-JitGuard-CLI-Minimum-Version", "1.0.0")
			w.WriteHeader(http.StatusUpgradeRequired)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "cli_version_unsupported", "detail": "below minimum"})
		}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 4 {
			t.Fatalf("exit code = %d, want 4; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "minimum supported version 1.0.0") || !strings.Contains(h.stderr.String(), "Upgrade") {
			t.Fatalf("stderr = %q, want upgrade instruction", h.stderr.String())
		}
		if h.stdout.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", h.stdout.String())
		}
	})

	t.Run("on submit", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("X-JitGuard-CLI-Latest-Version", "1.2.0")
			w.Header().Set("X-JitGuard-CLI-Minimum-Version", "1.0.0")
			w.WriteHeader(http.StatusUpgradeRequired)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "cli_version_unsupported", "detail": "below minimum"})
		}
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 4 {
			t.Fatalf("exit code = %d, want 4; stderr=%q", code, h.stderr.String())
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 1 {
			t.Fatalf("create calls = %d, want 1 (no retry on 426)", len(creates))
		}
		if h.stdout.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", h.stdout.String())
		}
	})
}

func TestRequestNotLoggedInFailsClearlyWithoutNetworkCall(t *testing.T) {
	fixture := newRequestAPI()
	h := newHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 0 {
		t.Fatalf("API called without credentials")
	}
	if !strings.Contains(h.stderr.String(), "not logged in") {
		t.Fatalf("stderr = %q, want not logged in", h.stderr.String())
	}
}

func TestRequestOutcomeExitCodesAndMessages(t *testing.T) {
	cases := []struct {
		displayState string
		wantCode     int
		wantText     string
	}{
		{displayState: "granted", wantCode: 0, wantText: "granted"},
		{displayState: "denied", wantCode: 1, wantText: "denied"},
		{displayState: "rejected", wantCode: 1, wantText: "rejected"},
		{displayState: "failed", wantCode: 1, wantText: "failed"},
		{displayState: "expired", wantCode: 1, wantText: "expired"},
	}
	for _, tt := range cases {
		t.Run(tt.displayState, func(t *testing.T) {
			fixture := newRequestAPI()
			fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
				body := requestDetailBody(call.ID, tt.displayState)
				if tt.displayState == "denied" || tt.displayState == "rejected" {
					body["outcome"] = tt.displayState
					body["reasonCode"] = "policy_denied"
				}
				writeJSON(w, http.StatusOK, body, apiHeaders())
			}
			h := newRequestHarness(t, fixture)
			code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
			if code != tt.wantCode {
				t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", code, tt.wantCode, h.stdout.String(), h.stderr.String())
			}
			stdout := h.stdout.String()
			if !strings.Contains(stdout, requestAccessID) || !strings.Contains(stdout, tt.wantText) {
				t.Fatalf("stdout = %q, want id and %q", stdout, tt.wantText)
			}
			if tt.displayState == "denied" && !strings.Contains(stdout, "policy_denied") {
				t.Fatalf("stdout = %q, want reason code", stdout)
			}
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty outcome output", h.stderr.String())
			}
		})
	}
}

func TestRequestPendingExitsWithPendingCodeAndGuidance(t *testing.T) {
	for _, state := range []string{"checking", "pending_approval", "approved"} {
		t.Run(state, func(t *testing.T) {
			fixture := newRequestAPI()
			fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
				writeJSON(w, http.StatusOK, requestDetailBody(call.ID, state), apiHeaders())
			}
			h := newRequestHarness(t, fixture)
			code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
			if code != 3 {
				t.Fatalf("exit code = %d, want 3; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			stdout := h.stdout.String()
			for _, want := range []string{requestAccessID, "pending", "jitguard status", "jitguard watch " + requestAccessID} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want %q", stdout, want)
				}
			}
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", h.stderr.String())
			}
			_, detailCalls, _, _, _ := fixture.snapshot()
			if len(detailCalls) != 4 {
				t.Fatalf("detail calls = %d, want 4 bounded observations", len(detailCalls))
			}
			if sleeps := h.sleeper.durations(); len(sleeps) != 3 || sleeps[0] != 500*time.Millisecond {
				t.Fatalf("sleeps = %v, want 3 x 500ms", sleeps)
			}
		})
	}
}

func TestRequestObservationCatchesImmediateDecision(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(index int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		if index == 0 {
			writeJSON(w, http.StatusOK, requestDetailBody(call.ID, "pending_approval"), apiHeaders())
			return
		}
		writeJSON(w, http.StatusOK, requestDetailBody(call.ID, "granted"), apiHeaders())
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	_, details, _, _, _ := fixture.snapshot()
	if len(details) != 2 {
		t.Fatalf("detail calls = %d, want 2", len(details))
	}
	if sleeps := h.sleeper.durations(); len(sleeps) != 1 || sleeps[0] != 500*time.Millisecond {
		t.Fatalf("sleeps = %v, want [500ms]", sleeps)
	}
	if !strings.Contains(h.stdout.String(), "granted") {
		t.Fatalf("stdout = %q, want granted", h.stdout.String())
	}
}

func TestRequestObservationRespectsRateLimitRetryAfter(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(index int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		if index == 0 {
			writeProblemWithHeaders(w, http.StatusTooManyRequests, "rate_limited", "slow down", map[string]string{"Retry-After": "2"})
			return
		}
		writeJSON(w, http.StatusOK, requestDetailBody(call.ID, "granted"), apiHeaders())
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	if sleeps := h.sleeper.durations(); len(sleeps) != 1 || sleeps[0] != 2*time.Second {
		t.Fatalf("sleeps = %v, want [2s]", sleeps)
	}
}

func TestRequestObservationFailureIsClearAndIncludesID(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ detailCall) {
		writeProblem(w, http.StatusInternalServerError, "internal_error", "state store unavailable")
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, requestAccessID) || !strings.Contains(stderr, "could not be read") {
		t.Fatalf("stderr = %q, want submitted id and read failure", stderr)
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1 (no duplicate submission)", len(creates))
	}
}

func TestRequestJSONPendingAndDeniedOutputsAreClean(t *testing.T) {
	t.Run("pending", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
			writeJSON(w, http.StatusOK, requestDetailBody(call.ID, "pending_approval"), apiHeaders())
		}
		h := newRequestHarness(t, fixture)
		code := h.run("request", requestAccountID, requestPSName, "2h", "--json", "--endpoint", h.server.URL)
		if code != 3 {
			t.Fatalf("exit code = %d, want 3; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
		lines := nonEmptyLines(h.stdout.String())
		if len(lines) != 1 {
			t.Fatalf("stdout lines = %v, want one JSON document", lines)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &out); err != nil {
			t.Fatalf("stdout is not JSON: %q: %v", lines[0], err)
		}
		if out["accessRequestId"] != requestAccessID || out["displayState"] != "pending_approval" || out["pending"] != true {
			t.Fatalf("JSON = %v", out)
		}
		if out["statusCommand"] != "jitguard status" || out["watchCommand"] != "jitguard watch "+requestAccessID {
			t.Fatalf("JSON guidance = %v", out)
		}
		if h.stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want clean JSON stderr", h.stderr.String())
		}
	})

	t.Run("denied", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
			body := requestDetailBody(call.ID, "denied")
			body["outcome"] = "denied"
			body["reasonCode"] = "policy_denied"
			writeJSON(w, http.StatusOK, body, apiHeaders())
		}
		h := newRequestHarness(t, fixture)
		code := h.run("request", requestAccountID, requestPSName, "2h", "--json", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(h.stdout.String())), &out); err != nil {
			t.Fatalf("stdout is not JSON: %q: %v", h.stdout.String(), err)
		}
		if out["displayState"] != "denied" || out["outcome"] != "denied" || out["reasonCode"] != "policy_denied" || out["pending"] != false {
			t.Fatalf("JSON = %v", out)
		}
		if h.stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want empty (outcome reported via JSON/exit code)", h.stderr.String())
		}
	})
}

func TestRequestServerDurationExceededIsClear(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":             400,
			"title":              "Bad Request",
			"detail":             "The requested duration exceeds the 48-hour maximum.",
			"error":              "duration_exceeded",
			"maxDurationSeconds": 172800,
		})
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "exceeds") || !strings.Contains(stderr, "48 hours") {
		t.Fatalf("stderr = %q, want duration exceeded with max", stderr)
	}
}

type scriptedWizard struct {
	keys      []tea.Msg
	called    bool
	options   []api.RequestOption
	prefill   tui.Prefill
	startStep int
	startView string
	selection tui.Selection
	err       error
}

func (s *scriptedWizard) run(_ context.Context, options []api.RequestOption, prefill tui.Prefill) (tui.Selection, error) {
	s.called = true
	s.options = options
	s.prefill = prefill
	tuiOptions := make([]tui.Option, 0, len(options))
	for _, option := range options {
		tuiOptions = append(tuiOptions, tui.Option{
			AccountID:          option.AccountID,
			AccountName:        option.AccountName,
			PermissionSetARN:   option.PermissionSetARN,
			PermissionSetName:  option.PermissionSetName,
			MaxDurationSeconds: option.MaxDurationSeconds,
			ReasonRequired:     option.ReasonRequired,
		})
	}
	model := tui.New(tuiOptions, prefill)
	s.startStep = model.Step()
	s.startView = model.View()
	for _, msg := range s.keys {
		updated, _ := model.Update(msg)
		model = updated.(*tui.Model)
		if model.Cancelled() {
			s.err = context.Canceled
			return tui.Selection{}, s.err
		}
	}
	selection, ok := model.Done()
	if !ok {
		s.err = fmt.Errorf("wizard did not complete at step %d: %s", model.Step(), model.View())
		return tui.Selection{}, s.err
	}
	s.selection = selection
	return selection, nil
}

func textKeys(text string) []tea.Msg {
	msgs := make([]tea.Msg, 0, len([]rune(text)))
	for _, r := range text {
		msgs = append(msgs, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return msgs
}

func keySequence(parts ...any) []tea.Msg {
	var msgs []tea.Msg
	for _, part := range parts {
		switch value := part.(type) {
		case tea.KeyMsg:
			msgs = append(msgs, value)
		case []tea.Msg:
			msgs = append(msgs, value...)
		default:
			panic("unsupported key sequence part")
		}
	}
	return msgs
}

var (
	enterKey = tea.KeyMsg{Type: tea.KeyEnter}
	escKey   = tea.KeyMsg{Type: tea.KeyEsc}
)

func TestRequestBareInTTYOpensWizardAndSubmits(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = true
	h.env["JITGUARD_ENDPOINT"] = h.server.URL
	wizard := &scriptedWizard{keys: keySequence(
		enterKey, enterKey,
		textKeys("2h"), enterKey,
		textKeys("incident response"), enterKey,
	)}
	h.deps.RunWizard = wizard.run

	code := h.run()
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	if !wizard.called {
		t.Fatalf("wizard was not invoked")
	}
	if wizard.startStep != 1 || wizard.prefill.AccountID != "" || wizard.prefill.PermissionSetARN != "" {
		t.Fatalf("wizard start step=%d prefill=%+v", wizard.startStep, wizard.prefill)
	}
	if len(wizard.options) != 1 || wizard.options[0].AccountID != requestAccountID {
		t.Fatalf("wizard options = %+v", wizard.options)
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1", len(creates))
	}
	body := decodeCreateBody(t, creates[0])
	if body["accountId"] != requestAccountID || body["permissionSetArn"] != requestPSARN || body["durationSeconds"] != float64(7200) || body["reason"] != "incident response" {
		t.Fatalf("create body = %v", body)
	}
}

func TestRequestPartialPositionalsOpenPrefilledWizard(t *testing.T) {
	t.Run("account only starts at permission set", func(t *testing.T) {
		fixture := newRequestAPI()
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		h.deps.IsTTY = true
		wizard := &scriptedWizard{keys: keySequence(
			enterKey,
			textKeys("2h"), enterKey,
			enterKey,
		)}
		h.deps.RunWizard = wizard.run
		code := h.run("request", requestAccountName, "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
		if wizard.startStep != 2 || wizard.prefill.AccountID != requestAccountID || wizard.prefill.PermissionSetARN != "" {
			t.Fatalf("start step=%d prefill=%+v", wizard.startStep, wizard.prefill)
		}
		if !strings.Contains(wizard.startView, "Production") && !strings.Contains(wizard.startView, requestAccountName) {
			t.Fatalf("prefilled view = %q, want locked account", wizard.startView)
		}
		creates, _, _, _, _ := fixture.snapshot()
		body := decodeCreateBody(t, creates[0])
		if body["permissionSetArn"] != requestPSARN || body["durationSeconds"] != float64(7200) {
			t.Fatalf("create body = %v", body)
		}
	})

	t.Run("account and permission set start at duration", func(t *testing.T) {
		fixture := newRequestAPI()
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		h.deps.IsTTY = true
		wizard := &scriptedWizard{keys: keySequence(
			textKeys("90m"), enterKey,
			textKeys("maintenance"), enterKey,
		)}
		h.deps.RunWizard = wizard.run
		code := h.run(requestAccountName, requestPSName, "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
		if wizard.startStep != 3 || wizard.prefill.AccountID != requestAccountID || wizard.prefill.PermissionSetARN != requestPSARN {
			t.Fatalf("start step=%d prefill=%+v", wizard.startStep, wizard.prefill)
		}
		creates, _, _, _, _ := fixture.snapshot()
		body := decodeCreateBody(t, creates[0])
		if body["durationSeconds"] != float64(5400) || body["reason"] != "maintenance" {
			t.Fatalf("create body = %v", body)
		}
	})

	t.Run("reason flag prefills TUI reason", func(t *testing.T) {
		fixture := newRequestAPI()
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		h.deps.IsTTY = true
		wizard := &scriptedWizard{keys: keySequence(
			enterKey,
			textKeys("2h"), enterKey,
			enterKey,
		)}
		h.deps.RunWizard = wizard.run
		code := h.run("request", requestAccountName, "--reason", "planned maintenance", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
		if wizard.prefill.Reason != "planned maintenance" {
			t.Fatalf("prefill = %+v, want reason", wizard.prefill)
		}
		creates, _, _, _, _ := fixture.snapshot()
		if body := decodeCreateBody(t, creates[0]); body["reason"] != "planned maintenance" {
			t.Fatalf("create body = %v, want prefilled reason", body)
		}
	})

	t.Run("complete positionals in TTY skip TUI", func(t *testing.T) {
		fixture := newRequestAPI()
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		h.deps.IsTTY = true
		wizard := &scriptedWizard{keys: keySequence(enterKey)}
		h.deps.RunWizard = wizard.run
		code := h.run(requestAccountName, requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		if wizard.called {
			t.Fatalf("TUI opened for complete positionals")
		}
	})

	t.Run("cancelled wizard exits 130 without submit", func(t *testing.T) {
		fixture := newRequestAPI()
		h := newRequestHarness(t, fixture)
		h.deps.IsTTY = true
		wizard := &scriptedWizard{keys: []tea.Msg{tea.KeyMsg{Type: tea.KeyCtrlC}}}
		h.deps.RunWizard = wizard.run
		code := h.run("request", requestAccountName, "--endpoint", h.server.URL)
		if code != 130 {
			t.Fatalf("exit code = %d, want 130; stderr=%q", code, h.stderr.String())
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 0 {
			t.Fatalf("POST called after cancelled wizard")
		}
	})

	t.Run("empty options fails without wizard", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.options = []map[string]any{}
		h := newRequestHarness(t, fixture)
		h.deps.IsTTY = true
		wizard := &scriptedWizard{keys: keySequence(enterKey)}
		h.deps.RunWizard = wizard.run
		code := h.run("--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		if wizard.called {
			t.Fatalf("wizard opened with no eligible options")
		}
		if !strings.Contains(h.stderr.String(), "no eligible") {
			t.Fatalf("stderr = %q, want no eligible error", h.stderr.String())
		}
	})

	t.Run("json refuses interactive wizard", func(t *testing.T) {
		fixture := newRequestAPI()
		h := newRequestHarness(t, fixture)
		h.deps.IsTTY = true
		wizard := &scriptedWizard{keys: keySequence(enterKey)}
		h.deps.RunWizard = wizard.run
		code := h.run("request", requestAccountName, "--json", "--endpoint", h.server.URL)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if wizard.called {
			t.Fatalf("wizard opened in JSON mode")
		}
	})
}

func TestRequestAlreadyActiveAccountWithNoEligibleOptions(t *testing.T) {
	fixture := newRequestAPI()
	fixture.options = []map[string]any{}
	fixture.activeItems = []map[string]any{{
		"accessRequestId":   "AR#active-only",
		"accountId":         requestAccountID,
		"accountName":       requestAccountName,
		"permissionSetArn":  requestPSARN,
		"permissionSetName": requestPSName,
		"displayState":      "granted",
		"state":             "approved",
		"promotion":         map[string]any{"promotionId": "promo-active", "status": "active", "startedAt": "2026-12-01T10:00:00.000Z"},
	}}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountName, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "already active") {
		t.Fatalf("stderr = %q, want already active", h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 0 {
		t.Fatalf("POST called for active-only pair")
	}
}

func TestRequestExactNameBeatsUniquePrefix(t *testing.T) {
	fixture := newRequestAPI()
	fixture.options = []map[string]any{
		optionRow("111111111111", "Prod", requestPSARN, requestPSName, requestMaxDuration, false),
		optionRow("222222222222", "Production", requestPSARN, requestPSName, requestMaxDuration, false),
	}
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	code := h.run("PROD", requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if body := decodeCreateBody(t, creates[0]); body["accountId"] != "111111111111" {
		t.Fatalf("body = %v, want exact-name account 111111111111", body)
	}
}

func TestRequestFlagPlacementAndFlagErrors(t *testing.T) {
	t.Run("flags between positionals and before shorthand", func(t *testing.T) {
		fixture := newRequestAPI()
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		code := h.run("--json", requestAccountName, requestPSName, "--endpoint", h.server.URL, "2h", "--reason", "interspersed")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		creates, _, _, _, _ := fixture.snapshot()
		body := decodeCreateBody(t, creates[0])
		if body["durationSeconds"] != float64(7200) || body["reason"] != "interspersed" {
			t.Fatalf("body = %v", body)
		}
		if lines := nonEmptyLines(h.stdout.String()); len(lines) != 1 {
			t.Fatalf("stdout = %q, want JSON output", h.stdout.String())
		}
	})

	t.Run("unknown request flag", func(t *testing.T) {
		fixture := newRequestAPI()
		h := newRequestHarness(t, fixture)
		code := h.run("request", requestAccountName, requestPSName, "2h", "--bogus", "--endpoint", h.server.URL)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "flag provided but not defined") {
			t.Fatalf("stderr = %q, want unknown flag", h.stderr.String())
		}
	})

	t.Run("missing reason argument", func(t *testing.T) {
		fixture := newRequestAPI()
		h := newRequestHarness(t, fixture)
		code := h.run("request", requestAccountName, requestPSName, "2h", "--reason")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "flag needs an argument") {
			t.Fatalf("stderr = %q, want missing argument error", h.stderr.String())
		}
	})

	t.Run("too many positionals", func(t *testing.T) {
		fixture := newRequestAPI()
		h := newRequestHarness(t, fixture)
		code := h.run("request", requestAccountName, requestPSName, "2h", "extra", "--endpoint", h.server.URL)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "at most three positional arguments") {
			t.Fatalf("stderr = %q, want positional count error", h.stderr.String())
		}
	})

	t.Run("reason longer than 500 characters", func(t *testing.T) {
		fixture := newRequestAPI()
		h := newRequestHarness(t, fixture)
		code := h.run("request", requestAccountName, requestPSName, "2h", "--reason", strings.Repeat("a", 501), "--endpoint", h.server.URL)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		_, _, optionCalls, _, _ := fixture.snapshot()
		if optionCalls != 0 {
			t.Fatalf("API called with oversized reason")
		}
	})

	t.Run("request help", func(t *testing.T) {
		fixture := newRequestAPI()
		h := newRequestHarness(t, fixture)
		code := h.run("request", "--help")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stdout.String(), "jitguard request") || !strings.Contains(h.stdout.String(), "-reason") {
			t.Fatalf("stdout = %q, want request usage", h.stdout.String())
		}
	})
}

func TestRequestSubmitRetriesBoundedOn503ThenFailsClearly(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		writeProblemWithHeaders(w, http.StatusServiceUnavailable, "publish_failed", "The access request could not be submitted. Retry the request.", map[string]string{"Retry-After": "1"})
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 4 {
		t.Fatalf("create calls = %d, want 4 bounded attempts", len(creates))
	}
	for i := 1; i < len(creates); i++ {
		if creates[i].Key != creates[0].Key || !bytes.Equal(creates[i].Body, creates[0].Body) {
			t.Fatalf("attempt %d changed key/body", i+1)
		}
	}
	sleeps := h.sleeper.durations()
	if len(sleeps) != 3 {
		t.Fatalf("sleeps = %v, want 3 retry delays", sleeps)
	}
	if !strings.Contains(h.stderr.String(), "could not submit") || !strings.Contains(h.stderr.String(), "4 attempts") {
		t.Fatalf("stderr = %q, want bounded failure message", h.stderr.String())
	}
}

func TestRequestNonRetryableServerErrorIsClear(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		writeProblem(w, http.StatusInternalServerError, "internal_error", "The request could not be completed.")
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1 (500 is not retried)", len(creates))
	}
	if !strings.Contains(h.stderr.String(), "The request could not be completed.") {
		t.Fatalf("stderr = %q, want server detail", h.stderr.String())
	}
}

func TestRequestObservationNotFoundFailsWithoutRetrying(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ detailCall) {
		writeProblem(w, http.StatusNotFound, "not_found", "Access request not found.")
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	_, details, _, _, _ := fixture.snapshot()
	if len(details) != 1 {
		t.Fatalf("detail calls = %d, want 1 (404 is not retried)", len(details))
	}
	if !strings.Contains(h.stderr.String(), requestAccessID) {
		t.Fatalf("stderr = %q, want submitted id", h.stderr.String())
	}
}

func TestRequestPrefilledUnknownAccountFailsBeforeWizard(t *testing.T) {
	fixture := newRequestAPI()
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = true
	wizard := &scriptedWizard{keys: keySequence(enterKey)}
	h.deps.RunWizard = wizard.run
	code := h.run("request", "missing", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if wizard.called {
		t.Fatalf("wizard opened for unknown account")
	}
	if !strings.Contains(h.stderr.String(), "no eligible account") {
		t.Fatalf("stderr = %q, want account resolution error", h.stderr.String())
	}
}

func TestRequestWizardRespectsEligibilityFilteringAndEdits(t *testing.T) {
	fixture := newRequestAPI()
	fixture.options = []map[string]any{
		optionRow(requestAccountID, requestAccountName, requestPSARN, requestPSName, requestMaxDuration, false),
		optionRow(requestAccountID, requestAccountName, "arn:aws:sso:::permissionSet/ssoins-test/ps-viewer", "JitGuard-Viewer", 7200, false),
	}
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = true
	// Both positionals are supplied, so the wizard starts at duration; edit
	// back to account, choose the other permission set, then finish.
	keys := keySequence(
		escKey, escKey, // duration -> permission set -> account
		enterKey,                                // choose account
		tea.KeyMsg{Type: tea.KeyDown}, enterKey, // choose Viewer
		textKeys("90m"), enterKey,
		textKeys("viewer access"), enterKey,
	)
	wizard := &scriptedWizard{keys: keys}
	h.deps.RunWizard = wizard.run
	code := h.run(requestAccountName, requestPSName, "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	body := decodeCreateBody(t, creates[0])
	if body["permissionSetArn"] != "arn:aws:sso:::permissionSet/ssoins-test/ps-viewer" || body["durationSeconds"] != float64(5400) {
		t.Fatalf("create body = %v, want edited Viewer pair with 90m", body)
	}
	if body["reason"] != "viewer access" {
		t.Fatalf("reason = %v", body["reason"])
	}
}
