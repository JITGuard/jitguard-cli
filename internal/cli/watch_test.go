package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/cli"
	"github.com/JITGuard/jitguard-cli/internal/testutil"
)

type watchResponse struct {
	detail  api.RequestDetail
	status  int
	problem api.ErrorCode
}

func newWatchHandler(t *testing.T, responses []watchResponse) (http.Handler, func() int) {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	handler := getRequestDetailHandler(t, "AR#watch", "20", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		call := calls
		calls++
		mu.Unlock()
		if call >= len(responses) {
			t.Errorf("unexpected extra watch call %d", call+1)
			http.Error(w, "unexpected", http.StatusInternalServerError)
			return
		}
		response := responses[call]
		if response.status != 0 && response.status != http.StatusOK {
			writeProblem(w, response.status, response.problem, "watch failed")
			return
		}
		writeJSON(w, http.StatusOK, response.detail, nil)
	})
	return handler, func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

func watchLifecycleResponses() []watchResponse {
	requestedAt := testutil.MustTime("2026-12-01T09:00:00Z")
	pending := testutil.DetailFrom(
		pendingSummary("AR#watch", requestedAt, ptrTime(testutil.MustTime("2026-12-01T17:00:00Z"))),
		testutil.WithApprovalID("approval-1"),
	)
	approved := testutil.DetailFrom(testutil.Summary("AR#watch", "approved", requestedAt))
	granted := testutil.DetailFrom(
		testutil.Summary("AR#watch", "granted", requestedAt, testutil.WithPromotion(
			testutil.Promotion(
				"GRANT#watch",
				"active",
				testutil.MustTime("2026-12-01T09:00:05Z"),
				testutil.WithPromotionExpiresAt(testutil.MustTime("2026-12-01T11:30:00Z")),
			),
		)),
		testutil.WithPromotionID("GRANT#watch"),
	)
	return []watchResponse{
		{detail: pending},
		{detail: approved},
		{detail: granted},
	}
}

func TestWatchLongPollsUntilTerminalAndPrintsTransitions(t *testing.T) {
	handler, callCount := newWatchHandler(t, watchLifecycleResponses())
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("watch", "AR#watch", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if callCount() != 3 {
		t.Fatalf("watch calls = %d, want 3", callCount())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	stdout := h.stdout.String()
	pendingAt := strings.Index(stdout, "pending approval — waiting on approval")
	approvedAt := strings.Index(stdout, "approved — awaiting grant")
	grantedAt := strings.Index(stdout, "granted — Promotion active")
	if pendingAt < 0 || approvedAt < 0 || grantedAt < 0 {
		t.Fatalf("stdout = %q, want all three lifecycle views", stdout)
	}
	if pendingAt > approvedAt || approvedAt > grantedAt {
		t.Fatalf("stdout = %q, want views in transition order", stdout)
	}
	for _, want := range []string{
		"AR#watch",
		"Prod (267047063437)",
		"JitGuard-Admin",
		"Approval expiry: 2026-12-01 17:00:00 UTC",
		"Expires: 2026-12-01 11:30:00 UTC",
		"Ctrl-C",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "Approval expiry: 2026-12-01 11:00:00 UTC") {
		t.Fatalf("stdout = %q, must not derive approval expiry from durationSeconds", stdout)
	}
}

func TestWatchJSONEmitsEachChangedView(t *testing.T) {
	handler, callCount := newWatchHandler(t, watchLifecycleResponses())
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("watch", "AR#watch", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if callCount() != 3 {
		t.Fatalf("watch calls = %d, want 3", callCount())
	}
	lines := nonEmptyLines(h.stdout.String())
	if len(lines) != 3 {
		t.Fatalf("json lines = %d, want 3: %q", len(lines), h.stdout.String())
	}
	wantStates := []string{"pending_approval", "approved", "granted"}
	views := make([]api.RequestDetail, len(lines))
	for i, line := range lines {
		if err := json.Unmarshal([]byte(line), &views[i]); err != nil {
			t.Fatalf("line %d is not valid JSON: %q: %v", i, line, err)
		}
		if views[i].AccessRequestID != "AR#watch" || string(views[i].DisplayState) != wantStates[i] {
			t.Fatalf("line %d = %+v, want AR#watch state %s", i, views[i], wantStates[i])
		}
	}
	if views[0].ApprovalExpiresAt == nil || !views[0].ApprovalExpiresAt.Equal(testutil.MustTime("2026-12-01T17:00:00Z")) {
		t.Fatalf("pending approvalExpiresAt = %v, want 17:00 UTC", views[0].ApprovalExpiresAt)
	}
	promotion := views[2].Promotion
	if promotion == nil || promotion.Status != "active" || promotion.PromotionID != "GRANT#watch" {
		t.Fatalf("final json = %+v", views[2])
	}
	if strings.Contains(h.stdout.String(), "Watching") || strings.Contains(h.stdout.String(), "Ctrl-C") {
		t.Fatalf("human text leaked into JSON stdout: %q", h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestWatchSkipsUnchangedPendingViewAndReissuesWait(t *testing.T) {
	requestedAt := testutil.MustTime("2026-12-01T09:00:00Z")
	pending := testutil.DetailFrom(pendingSummary("AR#watch", requestedAt, nil))
	granted := testutil.DetailFrom(
		testutil.Summary("AR#watch", "granted", requestedAt, testutil.WithPromotion(
			testutil.Promotion(
				"GRANT#watch",
				"active",
				testutil.MustTime("2026-12-01T09:00:05Z"),
				testutil.WithPromotionExpiresAt(testutil.MustTime("2026-12-01T11:30:00Z")),
			),
		)),
	)
	handler, callCount := newWatchHandler(t, []watchResponse{
		{detail: pending},
		{detail: pending},
		{detail: granted},
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("watch", "AR#watch", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if callCount() != 3 {
		t.Fatalf("watch calls = %d, want 3 (elapsed wait re-issued)", callCount())
	}
	stdout := h.stdout.String()
	if got := strings.Count(stdout, "pending approval — waiting on approval"); got != 1 {
		t.Fatalf("pending view printed %d times, want 1: %q", got, stdout)
	}
	if got := strings.Count(stdout, "Watching AR#watch"); got != 1 {
		t.Fatalf("watch header printed %d times, want 1: %q", got, stdout)
	}
	if !strings.Contains(stdout, "granted — Promotion active") {
		t.Fatalf("stdout = %q, want final granted transition", stdout)
	}
}

func TestWatchJSONSkipsUnchangedViews(t *testing.T) {
	requestedAt := testutil.MustTime("2026-12-01T09:00:00Z")
	pending := testutil.DetailFrom(pendingSummary("AR#watch", requestedAt, nil))
	granted := testutil.DetailFrom(testutil.Summary("AR#watch", "granted", requestedAt))
	handler, callCount := newWatchHandler(t, []watchResponse{
		{detail: pending},
		{detail: pending},
		{detail: granted},
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("watch", "AR#watch", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if callCount() != 3 {
		t.Fatalf("watch calls = %d, want 3 (elapsed wait re-issued)", callCount())
	}
	lines := nonEmptyLines(h.stdout.String())
	if len(lines) != 2 {
		t.Fatalf("json lines = %d, want 2 changed views: %q", len(lines), h.stdout.String())
	}
	var states []string
	for _, line := range lines {
		var body api.RequestDetail
		if err := json.Unmarshal([]byte(line), &body); err != nil {
			t.Fatalf("line is not valid JSON: %q: %v", line, err)
		}
		states = append(states, string(body.DisplayState))
	}
	if strings.Join(states, ",") != "pending_approval,granted" {
		t.Fatalf("json states = %v, want pending_approval,granted", states)
	}
}

func TestWatchPrintsViewWhenDetailChangesWithinSameState(t *testing.T) {
	requestedAt := testutil.MustTime("2026-12-01T09:00:00Z")
	first := testutil.DetailFrom(
		pendingSummary("AR#watch", requestedAt, ptrTime(testutil.MustTime("2026-12-01T17:00:00Z"))),
	)
	second := testutil.DetailFrom(pendingSummary("AR#watch", requestedAt, nil))
	denied := testutil.DetailFrom(testutil.Summary(
		"AR#watch",
		"denied",
		requestedAt,
		testutil.WithReasonCode("policy_denied"),
	))
	handler, callCount := newWatchHandler(t, []watchResponse{
		{detail: first},
		{detail: second},
		{detail: denied},
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("watch", "AR#watch", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if callCount() != 3 {
		t.Fatalf("watch calls = %d, want 3", callCount())
	}
	stdout := h.stdout.String()
	if got := strings.Count(stdout, "pending approval — waiting on approval"); got != 2 {
		t.Fatalf("pending view printed %d times, want 2: %q", got, stdout)
	}
	for _, want := range []string{"Approval expiry: 2026-12-01 17:00:00 UTC", "Approval expiry: unknown", "denied", "Reason code: policy_denied"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
}

func TestWatchStopsOnTerminalOutcome(t *testing.T) {
	denied := testutil.DetailFrom(testutil.Summary(
		"AR#watch",
		"denied",
		testutil.MustTime("2026-12-01T09:00:00Z"),
		testutil.WithReasonCode("policy_denied"),
	))
	handler, callCount := newWatchHandler(t, []watchResponse{{detail: denied}})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("watch", "AR#watch", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if callCount() != 1 {
		t.Fatalf("watch calls = %d, want 1 for terminal state", callCount())
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "denied") || !strings.Contains(stdout, "Reason code: policy_denied") {
		t.Fatalf("stdout = %q, want terminal denied view with reason code", stdout)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWatchCtrlCDetachesWithoutCancellingRequest(t *testing.T) {
	pending := testutil.DetailFrom(pendingSummary(
		"AR#watch",
		testutil.MustTime("2026-12-01T09:00:00Z"),
		nil,
	))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	methods := []string{}
	requestContextCanceled := false
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		methods = append(methods, req.Method)
		if calls == 1 {
			body, err := json.Marshal(pending)
			if err != nil {
				t.Errorf("marshal pending view: %v", err)
				return nil, err
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(body)),
				Request:    req,
			}, nil
		}
		cancel()
		<-req.Context().Done()
		requestContextCanceled = true
		return nil, req.Context().Err()
	})
	h := newHarness(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	h.authenticate()
	h.deps.HTTPClient = &http.Client{Transport: transport}
	h.deps.Stdout = &h.stdout
	h.deps.Stderr = &h.stderr

	code := cli.New(h.deps).Run(ctx, []string{"watch", "AR#watch", "--endpoint", h.server.URL})
	if code != 130 {
		t.Fatalf("exit code = %d, want 130; stderr=%q", code, h.stderr.String())
	}
	if calls != 2 {
		t.Fatalf("watch calls = %d, want 2", calls)
	}
	for i, method := range methods {
		if method != http.MethodGet {
			t.Fatalf("call %d method = %q, want GET only (detach must not mutate/cancel the request)", i+1, method)
		}
	}
	if !requestContextCanceled {
		t.Fatal("watch did not cancel its in-flight HTTP request context")
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "AR#watch") || !strings.Contains(stdout, "pending approval") {
		t.Fatalf("stdout = %q, want initial view printed before detach", stdout)
	}
}

func TestWatchNotFound(t *testing.T) {
	handler := getRequestDetailHandler(t, "AR#watch", "20", func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, http.StatusNotFound, "not_found", "Access request not found.")
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("watch", "AR#watch", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "AR#watch") || !strings.Contains(h.stderr.String(), "was not found") {
		t.Fatalf("stderr = %q, want clear not-found error", h.stderr.String())
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on not-found", h.stdout.String())
	}
}

func TestWatchAPIErrorIsClear(t *testing.T) {
	handler := getRequestDetailHandler(t, "AR#watch", "20", func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, http.StatusInternalServerError, "internal_error", "The request could not be completed.")
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("watch", "AR#watch", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "could not watch access request AR#watch") {
		t.Fatalf("stderr = %q, want action context", h.stderr.String())
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on API failure", h.stdout.String())
	}
}

func TestWatch426ExitsUpgradeRequired(t *testing.T) {
	handler := getRequestDetailHandler(t, "AR#watch", "20", func(w http.ResponseWriter, r *http.Request) {
		writeProblemWithHeaders(
			w,
			http.StatusUpgradeRequired,
			"cli_version_unsupported",
			"below minimum",
			versionHeaders("1.2.0", "1.0.0"),
		)
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("watch", "AR#watch", "--json", "--endpoint", h.server.URL)
	if code != 4 {
		t.Fatalf("exit code = %d, want 4; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "minimum supported version 1.0.0") || !strings.Contains(h.stderr.String(), "Upgrade") {
		t.Fatalf("stderr = %q, want upgrade instruction", h.stderr.String())
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty in JSON mode on refusal", h.stdout.String())
	}
}

func TestWatchNotLoggedIn(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("watch", "AR#watch")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "not logged in") {
		t.Fatalf("stderr = %q, want not logged in error", h.stderr.String())
	}
}

func TestWatchRequiresExactlyOneID(t *testing.T) {
	for _, args := range [][]string{
		{"watch"},
		{"watch", "AR#one", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := newHarness(t, noServerHandler(t))
			code := h.run(args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
			}
			if !strings.Contains(h.stderr.String(), "watch requires exactly one access request id") {
				t.Fatalf("stderr = %q, want usage error", h.stderr.String())
			}
		})
	}
}
