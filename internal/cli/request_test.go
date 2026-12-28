package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/cli"
	"github.com/JITGuard/jitguard-cli/internal/testutil"
	"github.com/JITGuard/jitguard-cli/internal/tui"
)

const (
	requestAccountID      = "267047063437"
	requestAccountName    = "the_wilmotts"
	requestPSARN          = "arn:aws:sso:::permissionSet/ssoins-test/ps-admin"
	requestPSName         = "JitGuard-Admin"
	requestViewerPSARN    = "arn:aws:sso:::permissionSet/ssoins-test/ps-viewer"
	requestViewerPSName   = "JitGuard-Viewer"
	requestAccessID       = "AR#01J8ZINTERACTION00000001"
	requestMaxDuration    = 172800
	requestListFailedCode = api.ErrorCode("list_failed")
)

var (
	requestRequestedAt        = testutil.MustTime("2026-12-01T10:00:00Z")
	requestUpdatedAt          = testutil.MustTime("2026-12-01T10:00:05Z")
	requestPromotionExpiresAt = testutil.MustTime("2026-12-01T12:00:05Z")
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
	options     []api.RequestOption
	activeItems []api.RequestSummary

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
		options: []api.RequestOption{defaultRequestOption()},
	}
}

func defaultRequestOption() api.RequestOption {
	return api.RequestOption{
		AccountID:          requestAccountID,
		AccountName:        requestAccountName,
		PermissionSetARN:   requestPSARN,
		PermissionSetName:  requestPSName,
		MaxDurationSeconds: requestMaxDuration,
	}
}

func requestDetail(id string, displayState api.RequestDisplayState) api.RequestDetail {
	state := string(displayState)
	switch displayState {
	case api.DisplayStateGranted:
		state = "approved"
	case api.DisplayStateDenied, api.DisplayStateRejected, api.DisplayStateFailed, api.DisplayStateExpired:
		state = string(displayState)
	}
	var promotion *api.RequestPromotion
	if displayState == api.DisplayStateGranted {
		promotion = &api.RequestPromotion{
			PromotionID: "promo-1",
			Status:      api.RequestStatusActive,
			StartedAt:   requestUpdatedAt,
			ExpiresAt:   &requestPromotionExpiresAt,
		}
	}
	return api.RequestDetail{
		RequestSummary: api.RequestSummary{
			AccessRequestID:   id,
			RequesterEmail:    "cli-user@test.com",
			PromotedEmail:     "cli-user@test.com",
			AccountID:         requestAccountID,
			AccountName:       requestAccountName,
			PermissionSetARN:  requestPSARN,
			PermissionSetName: requestPSName,
			RequestedAt:       requestRequestedAt,
			DurationSeconds:   7200,
			Reason:            "incident response",
			State:             state,
			DisplayState:      displayState,
			Promotion:         promotion,
		},
		UpdatedAt: requestUpdatedAt,
	}
}

func activeRequestSummary(id string) api.RequestSummary {
	return api.RequestSummary{
		AccessRequestID:   id,
		RequesterEmail:    "cli-user@test.com",
		PromotedEmail:     "cli-user@test.com",
		AccountID:         requestAccountID,
		AccountName:       requestAccountName,
		PermissionSetARN:  requestPSARN,
		PermissionSetName: requestPSName,
		RequestedAt:       requestRequestedAt,
		DurationSeconds:   7200,
		Reason:            "incident response",
		State:             "approved",
		DisplayState:      api.DisplayStateGranted,
		Promotion: &api.RequestPromotion{
			PromotionID: "promo-active",
			Status:      api.RequestStatusActive,
			StartedAt:   requestRequestedAt,
		},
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
		options := append([]api.RequestOption{}, a.options...)
		handler := a.optionsHandler
		a.mu.Unlock()
		if handler != nil {
			handler(w, r)
			return
		}
		writeJSON(w, http.StatusOK, api.RequestOptionsResponse{Options: options}, apiHeaders())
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
		writeJSON(w, http.StatusAccepted, api.CreateRequestResponse{
			AccessRequestID: requestAccessID,
			State:           "accepted",
		}, apiHeaders())
	case r.Method == http.MethodGet && path == "/api/v1/cli/requests":
		a.mu.Lock()
		a.activeCalls++
		items := append([]api.RequestSummary{}, a.activeItems...)
		status := a.activeStatus
		a.mu.Unlock()
		if r.URL.Query().Get("status") != api.RequestStatusActive {
			a.recordUnexpected(r)
			http.NotFound(w, r)
			return
		}
		if status != 0 {
			if status == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "1")
			}
			writeProblem(w, status, requestListFailedCode, "active promotions unavailable")
			return
		}
		writeJSON(w, http.StatusOK, api.RequestsPage{Items: items, NextCursor: nil}, apiHeaders())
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
		writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStateGranted), apiHeaders())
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

func newRequestHarness(t *testing.T, fixture *requestAPI) *harness {
	t.Helper()
	fixture.t = t
	h := newHarness(t, fixture)
	h.authenticate()
	return h
}

func decodeCreateBody(t *testing.T, call createCall) api.CreateRequestInput {
	t.Helper()
	var body api.CreateRequestInput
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
		writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStateGranted), apiHeaders())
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
	if body.AccountID != requestAccountID || body.PermissionSetARN != requestPSARN {
		t.Fatalf("create body = %+v", body)
	}
	if body.DurationSeconds != 7200 {
		t.Fatalf("durationSeconds = %d, want 7200", body.DurationSeconds)
	}
	if bytes.Contains(creates[0].Body, []byte(`"reason"`)) {
		t.Fatalf("body included absent reason: %s", creates[0].Body)
	}
	if details[0].ID != requestAccessID || details[0].Wait != "1" {
		t.Fatalf("detail call = %+v, want bounded GET with waitSeconds=1", details[0])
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
	if body.DurationSeconds != 5400 {
		t.Fatalf("durationSeconds = %d, want 5400", body.DurationSeconds)
	}
	if body.Reason != "incident response" {
		t.Fatalf("reason = %q, want incident response", body.Reason)
	}
	lines := nonEmptyLines(h.stdout.String())
	if len(lines) != 1 {
		t.Fatalf("stdout lines = %v, want one JSON document", lines)
	}
	var out cli.RequestOutcome
	if err := json.Unmarshal([]byte(lines[0]), &out); err != nil {
		t.Fatalf("stdout is not JSON: %q: %v", lines[0], err)
	}
	if out.AccessRequestID != requestAccessID {
		t.Fatalf("JSON accessRequestId = %q", out.AccessRequestID)
	}
	if out.DisplayState != api.DisplayStateGranted || out.State != "approved" {
		t.Fatalf("JSON state fields = %+v", out)
	}
	if out.AccountID != requestAccountID || out.PermissionSetName != requestPSName || out.DurationSeconds != 7200 {
		t.Fatalf("JSON request fields = %+v", out)
	}
	if out.Pending {
		t.Fatalf("JSON pending = %v, want false", out.Pending)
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
			if body.AccountID != tt.wantAcct || body.PermissionSetARN != tt.wantPS {
				t.Fatalf("body = %+v, want account %s ps %s", body, tt.wantAcct, tt.wantPS)
			}
		})
	}
}

func TestRequestAccountAmbiguityListsCandidateIDs(t *testing.T) {
	fixture := newRequestAPI()
	production := defaultRequestOption()
	production.AccountID = "111111111111"
	production.AccountName = "Production"
	preprod := defaultRequestOption()
	preprod.AccountID = "222222222222"
	preprod.AccountName = "Preprod"
	fixture.options = []api.RequestOption{production, preprod}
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
		audit := defaultRequestOption()
		audit.PermissionSetARN = "arn:aws:sso:::permissionSet/ssoins-test/ps-audit"
		audit.PermissionSetName = "JitGuard-Audit"
		fixture.options = []api.RequestOption{defaultRequestOption(), audit}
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
		viewer := defaultRequestOption()
		viewer.PermissionSetARN = requestViewerPSARN
		viewer.PermissionSetName = requestViewerPSName
		fixture.options = []api.RequestOption{viewer}
		fixture.activeItems = []api.RequestSummary{activeRequestSummary("AR#active1")}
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
			writeProblem(w, http.StatusConflict, api.ErrorCodePairAlreadyActive, "An active promotion already exists for this account and permission set.")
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
			writeProblem(w, http.StatusUnprocessableEntity, api.ErrorCodePairNotEligible, "The account and permission set are not eligible for you to request.")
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
		want  int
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
			if got := decodeCreateBody(t, creates[0]).DurationSeconds; got != tt.want {
				t.Fatalf("durationSeconds = %d, want %d", got, tt.want)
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
		option := defaultRequestOption()
		option.MaxDurationSeconds = 3600
		fixture.options = []api.RequestOption{option}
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
		code := h.run("version")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		_, _, optionCalls, _, _ := fixture.snapshot()
		if optionCalls != 0 {
			t.Fatalf("reserved subcommand treated as shorthand for an account")
		}
	})

	t.Run("account named like a subcommand is reachable via request long form", func(t *testing.T) {
		fixture := newRequestAPI()
		option := defaultRequestOption()
		option.AccountID = "999999999999"
		option.AccountName = "status"
		fixture.options = []api.RequestOption{option}
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		code := h.run("request", "status", requestPSName, "2h", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		creates, _, _, _, _ := fixture.snapshot()
		if len(creates) != 1 || decodeCreateBody(t, creates[0]).AccountID != "999999999999" {
			t.Fatalf("create calls = %+v", creates)
		}
	})
}

func TestRequestIdempotencyReusesKeyAndBodyOn503(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(index int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		if index == 0 {
			writeProblemWithHeaders(w, http.StatusServiceUnavailable, api.ErrorCodePublishFailed, "The access request could not be submitted. Retry the request.", map[string]string{"Retry-After": "2"})
			return
		}
		writeJSON(w, http.StatusAccepted, api.CreateRequestResponse{AccessRequestID: requestAccessID, State: "accepted"}, apiHeaders())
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
	if creates[0].Key != "test-idempotency-key-1" || creates[0].Key != creates[1].Key {
		t.Fatalf("Idempotency-Keys = %q and %q, want deterministic test-idempotency-key-1 reused", creates[0].Key, creates[1].Key)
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
		writeJSON(w, http.StatusAccepted, api.CreateRequestResponse{AccessRequestID: requestAccessID, State: "accepted"}, apiHeaders())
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
	if creates[0].Key != "test-idempotency-key-1" || creates[0].Key != creates[1].Key {
		t.Fatalf("Idempotency-Keys = %q and %q, want deterministic key reused", creates[0].Key, creates[1].Key)
	}
	if !bytes.Equal(creates[0].Body, creates[1].Body) {
		t.Fatalf("body bytes changed on retry: %q vs %q", creates[0].Body, creates[1].Body)
	}
}

func TestRequestIdempotencyInProgressRetriesAfterRetryAfter(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(index int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		if index == 0 {
			writeProblemWithHeaders(w, http.StatusConflict, api.ErrorCodeIdempotencyInProgress, "A request with this Idempotency-Key is still in progress. Retry shortly.", map[string]string{"Retry-After": "1"})
			return
		}
		writeJSON(w, http.StatusAccepted, api.CreateRequestResponse{AccessRequestID: requestAccessID, State: "accepted"}, apiHeaders())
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
		writeProblem(w, http.StatusConflict, api.ErrorCodeIdempotencyConflict, "This Idempotency-Key was already used with a different request body.")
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
	if creates[0].Key != "test-idempotency-key-1" || creates[1].Key != "test-idempotency-key-2" {
		t.Fatalf("Idempotency-Keys = %q and %q, want deterministic fresh keys", creates[0].Key, creates[1].Key)
	}
}

func TestRequestIdempotencyKeyGeneratorFailureStopsBeforeSubmit(t *testing.T) {
	fixture := newRequestAPI()
	h := newRequestHarness(t, fixture)
	h.keys.fail(errors.New("entropy unavailable"))
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 0 {
		t.Fatalf("POST called despite key generation failure: %d calls", len(creates))
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "entropy unavailable") {
		t.Fatalf("stderr = %q, want key generation failure", stderr)
	}
}

func TestRequestDefaultIdempotencyKeyFormat(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.NewIdempotencyKey = nil
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1", len(creates))
	}
	if !strings.HasPrefix(creates[0].Key, "jitguard-") || len(creates[0].Key) != len("jitguard-")+32 {
		t.Fatalf("Idempotency-Key = %q, want jitguard- prefix plus 32 hex characters", creates[0].Key)
	}
}

func TestRequestRateLimitRetriesThenSucceeds(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(index int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		if index == 0 {
			writeProblemWithHeaders(w, http.StatusTooManyRequests, api.ErrorCodeRateLimited, "Too many requests.", map[string]string{"Retry-After": "3"})
			return
		}
		writeJSON(w, http.StatusAccepted, api.CreateRequestResponse{AccessRequestID: requestAccessID, State: "accepted"}, apiHeaders())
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
}

func TestRequestRateLimitExhaustionFailsClearly(t *testing.T) {
	fixture := newRequestAPI()
	fixture.createHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ createCall) {
		writeProblemWithHeaders(w, http.StatusTooManyRequests, api.ErrorCodeRateLimited, "Too many requests.", map[string]string{"Retry-After": "3"})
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
}

func TestRequestUpgradeRequiredExits4(t *testing.T) {
	t.Run("on options", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.optionsHandler = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("X-JitGuard-CLI-Latest-Version", "1.2.0")
			w.Header().Set("X-JitGuard-CLI-Minimum-Version", "1.0.0")
			w.WriteHeader(http.StatusUpgradeRequired)
			_ = json.NewEncoder(w).Encode(api.Problem{Error: api.ErrorCodeCLIVersionUnsupported, Detail: "below minimum"})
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
			_ = json.NewEncoder(w).Encode(api.Problem{Error: api.ErrorCodeCLIVersionUnsupported, Detail: "below minimum"})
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
		displayState api.RequestDisplayState
		wantCode     int
		wantText     string
	}{
		{displayState: api.DisplayStateGranted, wantCode: 0, wantText: "granted"},
		{displayState: api.DisplayStateDenied, wantCode: 1, wantText: "denied"},
		{displayState: api.DisplayStateRejected, wantCode: 1, wantText: "rejected"},
		{displayState: api.DisplayStateFailed, wantCode: 1, wantText: "failed"},
		{displayState: api.DisplayStateExpired, wantCode: 1, wantText: "expired"},
	}
	for _, tt := range cases {
		t.Run(string(tt.displayState), func(t *testing.T) {
			fixture := newRequestAPI()
			fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
				body := requestDetail(call.ID, tt.displayState)
				if tt.displayState == api.DisplayStateDenied || tt.displayState == api.DisplayStateRejected {
					body.Outcome = string(tt.displayState)
					body.ReasonCode = "policy_denied"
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
			if tt.displayState == api.DisplayStateDenied && !strings.Contains(stdout, "policy_denied") {
				t.Fatalf("stdout = %q, want reason code", stdout)
			}
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty outcome output", h.stderr.String())
			}
		})
	}
}

func TestRequestPendingExitsWithPendingCodeAndGuidance(t *testing.T) {
	for _, state := range []api.RequestDisplayState{
		api.DisplayStateChecking,
		api.DisplayStatePendingApproval,
		api.DisplayStateApproved,
	} {
		t.Run(string(state), func(t *testing.T) {
			fixture := newRequestAPI()
			fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
				writeJSON(w, http.StatusOK, requestDetail(call.ID, state), apiHeaders())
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
			if len(detailCalls) != 10 {
				t.Fatalf("detail calls = %d, want 10 bounded observations", len(detailCalls))
			}
			for _, call := range detailCalls {
				if call.Wait != "1" {
					t.Fatalf("detail call waitSeconds = %q, want 1", call.Wait)
				}
			}
			if sleeps := h.sleeper.durations(); len(sleeps) != 0 {
				t.Fatalf("sleeps = %v, want no local sleep between bounded waits", sleeps)
			}
		})
	}
}

func TestRequestObservationCatchesImmediateDecision(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(index int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		if index == 0 {
			writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStatePendingApproval), apiHeaders())
			return
		}
		writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStateGranted), apiHeaders())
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
	if sleeps := h.sleeper.durations(); len(sleeps) != 0 {
		t.Fatalf("sleeps = %v, want none between bounded waits", sleeps)
	}
	if !strings.Contains(h.stdout.String(), "granted") {
		t.Fatalf("stdout = %q, want granted", h.stdout.String())
	}
}

func pendingApprovalDetail(id string) api.RequestDetail {
	detail := requestDetail(id, api.DisplayStatePendingApproval)
	detail.ApprovalID = "approval-1"
	expiry := testutil.MustTime("2026-12-01T18:00:00Z")
	detail.ApprovalExpiresAt = &expiry
	return detail
}

func TestRequestAutoApproveImmediateExitsZero(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	_, details, _, _, _ := fixture.snapshot()
	if len(details) != 1 {
		t.Fatalf("detail calls = %d, want 1 immediate observation", len(details))
	}
	if details[0].Wait != "1" {
		t.Fatalf("detail call waitSeconds = %q, want 1", details[0].Wait)
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "granted") {
		t.Fatalf("stdout = %q, want granted outcome", stdout)
	}
	if strings.Contains(stdout, "Wait for the decision") {
		t.Fatalf("stdout = %q, must not print wait guidance after immediate grant", stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestRequestWaitsThroughPendingUntilGrantedDecision(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(index int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		switch {
		case index < 5:
			writeJSON(w, http.StatusOK, pendingApprovalDetail(call.ID), apiHeaders())
		case index == 5:
			writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStateApproved), apiHeaders())
		default:
			writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStateGranted), apiHeaders())
		}
	}
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	_, details, _, _, _ := fixture.snapshot()
	if len(details) != 7 {
		t.Fatalf("detail calls = %d, want 7 (waited through pending and approved)", len(details))
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "granted") || strings.Contains(stdout, "Wait for the decision") {
		t.Fatalf("stdout = %q, want granted without wait guidance", stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestRequestWaitsThroughPendingUntilDeniedDecision(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(index int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		if index < 5 {
			writeJSON(w, http.StatusOK, pendingApprovalDetail(call.ID), apiHeaders())
			return
		}
		denied := requestDetail(call.ID, api.DisplayStateDenied)
		denied.Outcome = "denied"
		denied.ReasonCode = "policy_denied"
		writeJSON(w, http.StatusOK, denied, apiHeaders())
	}
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	_, details, _, _, _ := fixture.snapshot()
	if len(details) != 6 {
		t.Fatalf("detail calls = %d, want 6 (waited through pending until denied)", len(details))
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "denied") || !strings.Contains(stdout, "policy_denied") {
		t.Fatalf("stdout = %q, want denied outcome with reason code", stdout)
	}
	if strings.Contains(stdout, "Wait for the decision") {
		t.Fatalf("stdout = %q, must not print wait guidance after denial", stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestRequestHumanApprovalWaitIsBoundedAndExitsWithWaitMessage(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		writeJSON(w, http.StatusOK, pendingApprovalDetail(call.ID), apiHeaders())
	}
	h := newRequestHarness(t, fixture)

	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	_, details, _, _, _ := fixture.snapshot()
	if len(details) != 10 {
		t.Fatalf("detail calls = %d, want 10 bounded observations before yielding", len(details))
	}
	for _, call := range details {
		if call.Wait != "1" {
			t.Fatalf("detail call waitSeconds = %q, want 1", call.Wait)
		}
	}
	stdout := h.stdout.String()
	for _, want := range []string{
		requestAccessID,
		"pending",
		"Check progress with: jitguard status",
		"Wait for the decision with: jitguard watch " + requestAccessID,
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "granted") {
		t.Fatalf("stdout = %q, must not report a decision while still pending", stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty pending output", h.stderr.String())
	}
}

func TestRequestObservationRespectsRateLimitRetryAfter(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(index int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		if index == 0 {
			writeProblemWithHeaders(w, http.StatusTooManyRequests, api.ErrorCodeRateLimited, "slow down", map[string]string{"Retry-After": "2"})
			return
		}
		writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStateGranted), apiHeaders())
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

func TestRequestObservationRetriesNotFoundUntilCreated(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(index int, w http.ResponseWriter, _ *http.Request, call detailCall) {
		if index == 0 {
			writeProblem(w, http.StatusNotFound, api.ErrorCodeNotFound, "Access request not found.")
			return
		}
		writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStateGranted), apiHeaders())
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

func TestRequestObservationNotFoundAfterAcceptedFallsBackToPending(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ detailCall) {
		writeProblem(w, http.StatusNotFound, api.ErrorCodeNotFound, "Access request not found.")
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	creates, details, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1 (no duplicate submission)", len(creates))
	}
	if len(details) != 10 {
		t.Fatalf("detail calls = %d, want 10 bounded observations", len(details))
	}
	if sleeps := h.sleeper.durations(); len(sleeps) != 9 || sleeps[0] != 500*time.Millisecond {
		t.Fatalf("sleeps = %v, want 9 x 500ms", sleeps)
	}
	stdout := h.stdout.String()
	for _, want := range []string{requestAccessID, "pending", "jitguard status", "jitguard watch " + requestAccessID} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty pending output", h.stderr.String())
	}
}

func TestRequestObservationNotFoundAfterAcceptedFallsBackToPendingJSON(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ detailCall) {
		writeProblem(w, http.StatusNotFound, api.ErrorCodeNotFound, "Access request not found.")
	}
	h := newRequestHarness(t, fixture)
	code := h.run("request", requestAccountID, requestPSName, "2h", "--reason", "deploy", "--json", "--endpoint", h.server.URL)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	lines := nonEmptyLines(h.stdout.String())
	if len(lines) != 1 {
		t.Fatalf("stdout lines = %v, want one JSON document", lines)
	}
	var out cli.RequestOutcome
	if err := json.Unmarshal([]byte(lines[0]), &out); err != nil {
		t.Fatalf("stdout is not JSON: %q: %v", lines[0], err)
	}
	if out.AccessRequestID != requestAccessID || out.DisplayState != api.DisplayStateChecking || out.State != "accepted" || !out.Pending {
		t.Fatalf("JSON pending fallback = %+v", out)
	}
	if out.StatusCommand != "jitguard status" || out.WatchCommand != "jitguard watch "+requestAccessID || out.Guidance == "" {
		t.Fatalf("JSON guidance fields = %+v", out)
	}
	if out.AccountID != requestAccountID || out.AccountName != requestAccountName ||
		out.PermissionSetARN != requestPSARN || out.PermissionSetName != requestPSName ||
		out.DurationSeconds != 7200 || out.Reason != "deploy" || out.Promotion != nil {
		t.Fatalf("JSON request fields = %+v", out)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want clean JSON stderr", h.stderr.String())
	}
}

func TestRequestObservationServerErrorsAfterAcceptedFallBackToPending(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ detailCall) {
		writeProblem(w, http.StatusInternalServerError, api.ErrorCode("internal_error"), "state store unavailable")
	}
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	creates, details, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1 (no duplicate submission)", len(creates))
	}
	if len(details) != 10 {
		t.Fatalf("detail calls = %d, want 10 bounded observations", len(details))
	}
	if sleeps := h.sleeper.durations(); len(sleeps) != 9 || sleeps[0] != 500*time.Millisecond {
		t.Fatalf("sleeps = %v, want 9 x 500ms", sleeps)
	}
	stdout := h.stdout.String()
	for _, want := range []string{requestAccessID, "pending", "jitguard status", "jitguard watch " + requestAccessID} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty pending output", h.stderr.String())
	}
}

func TestRequestObservationNetworkErrorsAfterAcceptedFallBackToPending(t *testing.T) {
	fixture := newRequestAPI()
	fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, _ detailCall) {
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
	}
	h := newRequestHarness(t, fixture)
	h.deps.HTTPClient = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	code := h.run(requestAccountID, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	creates, details, _, _, _ := fixture.snapshot()
	if len(creates) != 1 {
		t.Fatalf("create calls = %d, want 1 (no duplicate submission)", len(creates))
	}
	if len(details) != 10 {
		t.Fatalf("detail calls = %d, want 10 bounded observations", len(details))
	}
	if sleeps := h.sleeper.durations(); len(sleeps) != 9 || sleeps[0] != 500*time.Millisecond {
		t.Fatalf("sleeps = %v, want 9 x 500ms", sleeps)
	}
	if !strings.Contains(h.stdout.String(), requestAccessID) || !strings.Contains(h.stdout.String(), "pending") {
		t.Fatalf("stdout = %q, want pending outcome with id", h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty pending output", h.stderr.String())
	}
}

func TestRequestJSONPendingAndDeniedOutputsAreClean(t *testing.T) {
	t.Run("pending", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
			writeJSON(w, http.StatusOK, requestDetail(call.ID, api.DisplayStatePendingApproval), apiHeaders())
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
		var out cli.RequestOutcome
		if err := json.Unmarshal([]byte(lines[0]), &out); err != nil {
			t.Fatalf("stdout is not JSON: %q: %v", lines[0], err)
		}
		if out.AccessRequestID != requestAccessID || out.DisplayState != api.DisplayStatePendingApproval || !out.Pending {
			t.Fatalf("JSON = %+v", out)
		}
		if out.StatusCommand != "jitguard status" || out.WatchCommand != "jitguard watch "+requestAccessID {
			t.Fatalf("JSON guidance = %+v", out)
		}
		if h.stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want clean JSON stderr", h.stderr.String())
		}
	})

	t.Run("denied", func(t *testing.T) {
		fixture := newRequestAPI()
		fixture.detailHandler = func(_ int, w http.ResponseWriter, _ *http.Request, call detailCall) {
			body := requestDetail(call.ID, api.DisplayStateDenied)
			body.Outcome = "denied"
			body.ReasonCode = "policy_denied"
			writeJSON(w, http.StatusOK, body, apiHeaders())
		}
		h := newRequestHarness(t, fixture)
		code := h.run("request", requestAccountID, requestPSName, "2h", "--json", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
		var out cli.RequestOutcome
		if err := json.Unmarshal([]byte(strings.TrimSpace(h.stdout.String())), &out); err != nil {
			t.Fatalf("stdout is not JSON: %q: %v", h.stdout.String(), err)
		}
		if out.DisplayState != api.DisplayStateDenied || out.Outcome != "denied" || out.ReasonCode != "policy_denied" || out.Pending {
			t.Fatalf("JSON = %+v", out)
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
		_ = json.NewEncoder(w).Encode(api.Problem{
			Status:             400,
			Title:              "Bad Request",
			Detail:             "The requested duration exceeds the 48-hour maximum.",
			Error:              api.ErrorCodeDurationExceeded,
			MaxDurationSeconds: 172800,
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
	prefill   api.CreateRequestInput
	startStep int
	startView string
	selection api.CreateRequestInput
	err       error
}

func (s *scriptedWizard) run(_ context.Context, options []api.RequestOption, prefill api.CreateRequestInput) (api.CreateRequestInput, error) {
	s.called = true
	s.options = options
	s.prefill = prefill
	model := tui.New(options, prefill)
	s.startStep = model.Step()
	s.startView = model.View()
	for _, msg := range s.keys {
		updated, _ := model.Update(msg)
		model = updated.(*tui.Model)
		if model.Cancelled() {
			s.err = context.Canceled
			return api.CreateRequestInput{}, s.err
		}
	}
	selection, ok := model.Done()
	if !ok {
		s.err = fmt.Errorf("wizard did not complete at step %d: %s", model.Step(), model.View())
		return api.CreateRequestInput{}, s.err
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
	h.deps.IsTTY = func(io.Reader) bool { return true }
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
	if body.AccountID != requestAccountID || body.PermissionSetARN != requestPSARN || body.DurationSeconds != 7200 || body.Reason != "incident response" {
		t.Fatalf("create body = %+v", body)
	}
}

func TestRequestBareInvocationAcceptsReasonAndEndpointFlags(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
	wizard := &scriptedWizard{keys: keySequence(
		enterKey, enterKey,
		textKeys("2h"), enterKey,
		enterKey,
	)}
	h.deps.RunWizard = wizard.run

	code := h.run("--reason", "deploy", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	if !wizard.called || wizard.startStep != 1 {
		t.Fatalf("wizard called=%v startStep=%d", wizard.called, wizard.startStep)
	}
	if wizard.prefill.Reason != "deploy" {
		t.Fatalf("prefill = %+v, want reason deploy", wizard.prefill)
	}
	creates, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 1 || len(creates) != 1 {
		t.Fatalf("option calls=%d create calls=%d, want 1 and 1", optionCalls, len(creates))
	}
	if body := decodeCreateBody(t, creates[0]); body.Reason != "deploy" || body.DurationSeconds != 7200 {
		t.Fatalf("create body = %+v, want prefilled reason deploy", body)
	}
}

func TestRequestBareJSONFlagRefusesInteractiveWizard(t *testing.T) {
	fixture := newRequestAPI()
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
	wizard := &scriptedWizard{keys: keySequence(enterKey)}
	h.deps.RunWizard = wizard.run

	code := h.run("--json", "--endpoint", h.server.URL)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
	}
	if wizard.called {
		t.Fatalf("wizard opened in JSON mode")
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "Usage:") || strings.Contains(stderr, "flag provided but not defined") {
		t.Fatalf("stderr = %q, want usage without flag error", stderr)
	}
}

func TestRequestPartialAccountStartsWizardAtPermissionSet(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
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
	if !strings.Contains(wizard.startView, requestAccountName) {
		t.Fatalf("prefilled view = %q, want locked account", wizard.startView)
	}
	creates, _, _, _, _ := fixture.snapshot()
	body := decodeCreateBody(t, creates[0])
	if body.PermissionSetARN != requestPSARN || body.DurationSeconds != 7200 {
		t.Fatalf("create body = %+v", body)
	}
}

func TestRequestPartialAccountAndPermissionSetStartWizardAtDuration(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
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
	if body.DurationSeconds != 5400 || body.Reason != "maintenance" {
		t.Fatalf("create body = %+v", body)
	}
}

func TestRequestReasonFlagPrefillsWizard(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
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
	if body := decodeCreateBody(t, creates[0]); body.Reason != "planned maintenance" {
		t.Fatalf("create body = %+v, want prefilled reason", body)
	}
}

func TestRequestCompletePositionalsSkipWizardInTTY(t *testing.T) {
	fixture := newRequestAPI()
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
	wizard := &scriptedWizard{keys: keySequence(enterKey)}
	h.deps.RunWizard = wizard.run
	code := h.run(requestAccountName, requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if wizard.called {
		t.Fatalf("TUI opened for complete positionals")
	}
}

func TestRequestCancelledWizardExitsWithInterruptedCode(t *testing.T) {
	fixture := newRequestAPI()
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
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
}

func TestRequestEmptyOptionsFailsWithoutWizard(t *testing.T) {
	fixture := newRequestAPI()
	fixture.options = []api.RequestOption{}
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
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
}

func TestRequestJSONModeRefusesWizard(t *testing.T) {
	fixture := newRequestAPI()
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
	wizard := &scriptedWizard{keys: keySequence(enterKey)}
	h.deps.RunWizard = wizard.run
	code := h.run("request", requestAccountName, "--json", "--endpoint", h.server.URL)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
	}
	if wizard.called {
		t.Fatalf("wizard opened in JSON mode")
	}
}

func TestRequestAlreadyActiveAccountWithNoEligibleOptions(t *testing.T) {
	fixture := newRequestAPI()
	fixture.options = []api.RequestOption{}
	fixture.activeItems = []api.RequestSummary{activeRequestSummary("AR#active-only")}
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
	prod := defaultRequestOption()
	prod.AccountID = "111111111111"
	prod.AccountName = "Prod"
	production := defaultRequestOption()
	production.AccountID = "222222222222"
	production.AccountName = "Production"
	fixture.options = []api.RequestOption{prod, production}
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	code := h.run("PROD", requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, _, _ := fixture.snapshot()
	if body := decodeCreateBody(t, creates[0]); body.AccountID != "111111111111" {
		t.Fatalf("body = %+v, want exact-name account 111111111111", body)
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
		if body.DurationSeconds != 7200 || body.Reason != "interspersed" {
			t.Fatalf("body = %+v", body)
		}
		if lines := nonEmptyLines(h.stdout.String()); len(lines) != 1 {
			t.Fatalf("stdout = %q, want JSON output", h.stdout.String())
		}
	})

	t.Run("json flag boolean form", func(t *testing.T) {
		fixture := newRequestAPI()
		grantAllDetails(fixture)
		h := newRequestHarness(t, fixture)
		code := h.run(requestAccountName, requestPSName, "2h", "--json=false", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		stdout := h.stdout.String()
		if strings.HasPrefix(strings.TrimSpace(stdout), "{") || !strings.Contains(stdout, "granted") {
			t.Fatalf("stdout = %q, want human output with --json=false", stdout)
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
		writeProblemWithHeaders(w, http.StatusServiceUnavailable, api.ErrorCodePublishFailed, "The access request could not be submitted. Retry the request.", map[string]string{"Retry-After": "1"})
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
		writeProblem(w, http.StatusInternalServerError, api.ErrorCode("internal_error"), "The request could not be completed.")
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

func TestRequestActiveListFailureDuringPermissionSetResolutionIsDistinctError(t *testing.T) {
	fixture := newRequestAPI()
	fixture.activeStatus = http.StatusInternalServerError
	h := newRequestHarness(t, fixture)
	code := h.run(requestAccountName, "Billing", "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, activeCalls, _ := fixture.snapshot()
	if len(creates) != 0 {
		t.Fatalf("POST called despite active-promotions failure")
	}
	if activeCalls != 1 {
		t.Fatalf("active calls = %d, want 1", activeCalls)
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "could not check active promotions") || strings.Contains(stderr, "not eligible") {
		t.Fatalf("stderr = %q, want infrastructure error distinct from not eligible", stderr)
	}
}

func TestRequestActiveListFailureDuringAccountResolutionIsDistinctError(t *testing.T) {
	fixture := newRequestAPI()
	fixture.activeStatus = http.StatusInternalServerError
	h := newRequestHarness(t, fixture)
	code := h.run("missing", requestPSName, "2h", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	creates, _, _, activeCalls, _ := fixture.snapshot()
	if len(creates) != 0 {
		t.Fatalf("POST called despite active-promotions failure")
	}
	if activeCalls != 1 {
		t.Fatalf("active calls = %d, want 1", activeCalls)
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "could not check active promotions") || strings.Contains(stderr, "no eligible account") {
		t.Fatalf("stderr = %q, want infrastructure error distinct from missing account", stderr)
	}
}

func TestRequestPrefilledUnknownAccountFailsBeforeWizard(t *testing.T) {
	fixture := newRequestAPI()
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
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
	viewer := defaultRequestOption()
	viewer.PermissionSetARN = requestViewerPSARN
	viewer.PermissionSetName = requestViewerPSName
	viewer.MaxDurationSeconds = 7200
	fixture.options = []api.RequestOption{defaultRequestOption(), viewer}
	grantAllDetails(fixture)
	h := newRequestHarness(t, fixture)
	h.deps.IsTTY = func(io.Reader) bool { return true }
	// Both positionals are supplied, so the wizard starts at duration and edits back.
	keys := keySequence(
		escKey, escKey,
		enterKey,
		tea.KeyMsg{Type: tea.KeyDown}, enterKey,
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
	if body.PermissionSetARN != requestViewerPSARN || body.DurationSeconds != 5400 {
		t.Fatalf("create body = %+v, want edited Viewer pair with 90m", body)
	}
	if body.Reason != "viewer access" {
		t.Fatalf("reason = %q", body.Reason)
	}
}
