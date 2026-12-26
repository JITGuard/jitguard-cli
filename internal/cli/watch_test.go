package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/cli"
)

type watchResponse struct {
	detail  map[string]any
	status  int
	problem string
}

func newWatchHandler(t *testing.T, responses []watchResponse) (http.Handler, func() int) {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		call := calls
		calls++
		mu.Unlock()
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/api/v1/cli/requests/AR#watch" {
			t.Errorf("path = %q, want /api/v1/cli/requests/AR#watch", r.URL.Path)
		}
		if !strings.Contains(r.RequestURI, "AR%23watch") {
			t.Errorf("RequestURI = %q, want escaped id", r.RequestURI)
		}
		if r.Header.Get("Authorization") != "Bearer "+testAccess {
			t.Errorf("Authorization = %q, want bearer token", r.Header.Get("Authorization"))
		}
		requireQuery(t, r, "waitSeconds", "20")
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
	pending := detailJSON("AR#watch", "pending_approval", "2026-12-01T09:00:00.000Z")
	pending["approvalId"] = "approval-1"
	approved := detailJSON("AR#watch", "approved", "2026-12-01T09:00:00.000Z")
	granted := detailJSON("AR#watch", "granted", "2026-12-01T09:00:00.000Z")
	granted["promotionId"] = "GRANT#watch"
	granted["promotion"] = map[string]any{
		"promotionId": "GRANT#watch",
		"status":      "active",
		"startedAt":   "2026-12-01T09:00:05.000Z",
		"expiresAt":   "2026-12-01T11:30:00.000Z",
	}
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
	for _, want := range []string{"AR#watch", "Prod (267047063437)", "JitGuard-Admin", "Expires: 2026-12-01 11:30:00 UTC", "Ctrl-C"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
}

func TestWatchJSONEmitsEachView(t *testing.T) {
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
	for i, line := range lines {
		var body map[string]any
		if err := json.Unmarshal([]byte(line), &body); err != nil {
			t.Fatalf("line %d is not valid JSON: %q: %v", i, line, err)
		}
		if body["accessRequestId"] != "AR#watch" || body["displayState"] != wantStates[i] {
			t.Fatalf("line %d = %v, want AR#watch state %s", i, body, wantStates[i])
		}
		if i == 2 {
			promotion, ok := body["promotion"].(map[string]any)
			if !ok || promotion["status"] != "active" || promotion["promotionId"] != "GRANT#watch" {
				t.Fatalf("final json = %v", body)
			}
		}
	}
	if strings.Contains(h.stdout.String(), "Watching") || strings.Contains(h.stdout.String(), "Ctrl-C") {
		t.Fatalf("human text leaked into JSON stdout: %q", h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestWatchPrintsLatestViewWhenWaitElapsesAndReissues(t *testing.T) {
	pending := detailJSON("AR#watch", "pending_approval", "2026-12-01T09:00:00.000Z")
	granted := detailJSON("AR#watch", "granted", "2026-12-01T09:00:00.000Z")
	granted["promotion"] = map[string]any{
		"promotionId": "GRANT#watch",
		"status":      "active",
		"startedAt":   "2026-12-01T09:00:05.000Z",
		"expiresAt":   "2026-12-01T11:30:00.000Z",
	}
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
	if got := strings.Count(stdout, "pending approval — waiting on approval"); got != 2 {
		t.Fatalf("pending view printed %d times, want 2 (initial + elapsed wait): %q", got, stdout)
	}
	if !strings.Contains(stdout, "granted — Promotion active") {
		t.Fatalf("stdout = %q, want final granted transition", stdout)
	}
}

func TestWatchStopsOnTerminalOutcome(t *testing.T) {
	denied := detailJSON("AR#watch", "denied", "2026-12-01T09:00:00.000Z")
	denied["reasonCode"] = "policy_denied"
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

func TestWatchCtrlCDetachesWithoutCancellingRequest(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	methods := []string{}
	secondStarted := make(chan struct{})
	requestCancelled := make(chan struct{})
	var secondOnce sync.Once
	var cancelOnce sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		call := calls
		methods = append(methods, r.Method)
		mu.Unlock()
		if call == 1 {
			writeJSON(w, http.StatusOK, detailJSON("AR#watch", "pending_approval", "2026-12-01T09:00:00.000Z"), nil)
			return
		}
		secondOnce.Do(func() { close(secondStarted) })
		<-r.Context().Done()
		cancelOnce.Do(func() { close(requestCancelled) })
	})
	h := newHarness(t, handler)
	h.authenticate()
	h.deps.Stdout = &h.stdout
	h.deps.Stderr = &h.stderr
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- cli.New(h.deps).Run(ctx, []string{"watch", "AR#watch", "--endpoint", h.server.URL})
	}()

	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("watch never issued the second long-poll")
	}
	cancel()
	select {
	case code := <-done:
		if code != 130 {
			t.Fatalf("exit code = %d, want 130; stderr=%q", code, h.stderr.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not detach promptly after Ctrl-C")
	}
	select {
	case <-requestCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not cancel its in-flight HTTP request context")
	}
	mu.Lock()
	gotCalls := calls
	gotMethods := append([]string(nil), methods...)
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("watch calls = %d, want 2", gotCalls)
	}
	for i, method := range gotMethods {
		if method != http.MethodGet {
			t.Fatalf("call %d method = %q, want GET only (detach must not mutate/cancel the request)", i+1, method)
		}
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "AR#watch") || !strings.Contains(stdout, "pending approval") {
		t.Fatalf("stdout = %q, want initial view printed before detach", stdout)
	}
}

func TestWatchErrorsAndExitCodes(t *testing.T) {
	t.Run("not found", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	})

	t.Run("api failure", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	})

	t.Run("upgrade required", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("X-JitGuard-CLI-Latest-Version", "1.2.0")
			w.Header().Set("X-JitGuard-CLI-Minimum-Version", "1.0.0")
			w.WriteHeader(http.StatusUpgradeRequired)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"title":  "Upgrade Required",
				"status": 426,
				"error":  "cli_version_unsupported",
				"detail": "below minimum",
			})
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
	})

	t.Run("not logged in", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("server must not be called without credentials")
		}))
		code := h.run("watch", "AR#watch", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "not logged in") {
			t.Fatalf("stderr = %q, want not logged in error", h.stderr.String())
		}
	})

	t.Run("missing id", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("server must not be called on usage error")
		}))
		code := h.run("watch")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "watch requires exactly one access request id") {
			t.Fatalf("stderr = %q, want usage error", h.stderr.String())
		}
	})

	t.Run("extra args", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("server must not be called on usage error")
		}))
		code := h.run("watch", "AR#one", "extra")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "watch requires exactly one access request id") {
			t.Fatalf("stderr = %q, want usage error", h.stderr.String())
		}
	})
}
