package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/testutil"
)

func historyTerminalPage(prefix string, count int) []api.RequestSummary {
	items := make([]api.RequestSummary, 0, count)
	for i := 0; i < count; i++ {
		items = append(items, testutil.Summary(
			fmt.Sprintf("AR#%s-%02d", prefix, i),
			"denied",
			testutil.MustTime("2026-12-01T10:00:00Z"),
			testutil.WithReasonCode("policy_denied"),
		))
	}
	return items
}

type historyPage struct {
	items []api.RequestSummary
	next  *string
}

func newHistoryPaginationHandler(t *testing.T, pages map[string]historyPage) (http.Handler, func() []string) {
	t.Helper()
	var mu sync.Mutex
	seen := []string{}
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if _, present := r.URL.Query()["status"]; present {
			t.Errorf("history must not send a status filter: %q", r.RequestURI)
		}
		cursor := r.URL.Query().Get("cursor")
		mu.Lock()
		seen = append(seen, cursor)
		mu.Unlock()
		page, ok := pages[cursor]
		if !ok {
			t.Errorf("unexpected cursor %q", cursor)
			writeRequestsPage(w, api.RequestsPage{})
			return
		}
		writeRequestsPage(w, api.RequestsPage{Items: page.items, NextCursor: page.next})
	})
	return handler, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func TestHistoryListsTerminalOutcomesNewestFirst(t *testing.T) {
	denied := testutil.Summary("AR#denied", "denied", testutil.MustTime("2026-12-01T10:08:00Z"), testutil.WithReasonCode("policy_denied"))
	rejected := testutil.Summary("AR#rejected", "rejected", testutil.MustTime("2026-12-01T10:06:00Z"), testutil.WithReasonCode("management_account_unsupported"))
	failed := testutil.Summary("AR#failed", "failed", testutil.MustTime("2026-12-01T10:04:00Z"), testutil.WithReasonCode("sso_error"))
	expired := testutil.Summary("AR#expired", "expired", testutil.MustTime("2026-12-01T10:02:00Z"), testutil.WithReasonCode("approval_expired"))
	items := []api.RequestSummary{
		activeSummary("AR#active-new", "GRANT#active-new", testutil.MustTime("2026-12-01T10:10:00Z"), testutil.MustTime("2026-12-01T12:10:00Z")),
		pendingSummary("AR#pending", testutil.MustTime("2026-12-01T10:09:00Z"), nil),
		denied,
		endedSummary(
			"AR#completed",
			"GRANT#completed",
			"completed",
			testutil.MustTime("2026-12-01T10:07:00Z"),
			testutil.MustTime("2026-12-01T10:07:05Z"),
			testutil.MustTime("2026-12-01T11:00:00Z"),
			testutil.MustTime("2026-12-01T10:30:00Z"),
			"expired",
		),
		rejected,
		endedSummary(
			"AR#cancelled",
			"GRANT#cancelled",
			"cancelled",
			testutil.MustTime("2026-12-01T10:05:00Z"),
			testutil.MustTime("2026-12-01T10:05:05Z"),
			testutil.MustTime("2026-12-01T11:00:00Z"),
			testutil.MustTime("2026-12-01T10:15:00Z"),
			"cancelled",
		),
		failed,
		activeSummary("AR#active-old", "GRANT#active-old", testutil.MustTime("2026-12-01T10:03:00Z"), testutil.MustTime("2026-12-01T12:03:00Z")),
		expired,
		testutil.Summary("AR#checking", "checking", testutil.MustTime("2026-12-01T10:01:00Z")),
		testutil.Summary("AR#approved", "approved", testutil.MustTime("2026-12-01T10:00:00Z")),
	}
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if _, present := r.URL.Query()["status"]; present {
			t.Errorf("history must not send a status filter: %q", r.RequestURI)
		}
		writeRequestsPage(w, api.RequestsPage{Items: items})
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("history", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	stdout := h.stdout.String()
	wantParts := []string{
		"AR#denied", "denied", "reason code: policy_denied",
		"AR#completed", "ended (Promotion completed)", "reason code: expired", "ended 2026-12-01 10:30:00 UTC",
		"AR#rejected", "rejected", "reason code: management_account_unsupported",
		"AR#cancelled", "ended (Promotion cancelled)", "reason code: cancelled",
		"AR#failed", "failed", "reason code: sso_error",
		"AR#expired", "expired", "reason code: approval_expired",
		"Prod (267047063437)", "JitGuard-Admin",
	}
	for _, want := range wantParts {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	for _, excluded := range []string{"AR#active-new", "AR#active-old", "AR#pending", "AR#checking", "AR#approved"} {
		if strings.Contains(stdout, excluded) {
			t.Fatalf("stdout = %q, must not list non-terminal %q", stdout, excluded)
		}
	}
	order := []string{"AR#denied", "AR#completed", "AR#rejected", "AR#cancelled", "AR#failed", "AR#expired"}
	previous := -1
	for _, id := range order {
		at := strings.Index(stdout, id)
		if at <= previous {
			t.Fatalf("stdout = %q, want newest-first order %v", stdout, order)
		}
		previous = at
	}
}

func TestHistoryDefaultStopsAtRecentTerminalOutcomesAndHintsAll(t *testing.T) {
	handler, cursors := newHistoryPaginationHandler(t, map[string]historyPage{
		"":         {items: historyTerminalPage("p1", 25), next: testutil.StringPtr("cursor-2")},
		"cursor-2": {items: historyTerminalPage("p2", 2)},
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "AR#p1-00") || !strings.Contains(stdout, "AR#p1-24") {
		t.Fatalf("stdout = %q, want first page terminal outcomes", stdout)
	}
	if strings.Contains(stdout, "AR#p2-") {
		t.Fatalf("stdout = %q, default history should stop after recent page", stdout)
	}
	if !strings.Contains(stdout, "history --all") {
		t.Fatalf("stdout = %q, want --all hint", stdout)
	}
	if got := cursors(); len(got) != 1 || got[0] != "" {
		t.Fatalf("cursors requested = %v, want only initial page", got)
	}
}

func TestHistoryAllFollowsNextCursorThroughEveryPage(t *testing.T) {
	handler, cursors := newHistoryPaginationHandler(t, map[string]historyPage{
		"":         {items: historyTerminalPage("p1", 25), next: testutil.StringPtr("cursor-2")},
		"cursor-2": {items: historyTerminalPage("p2", 2)},
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--all", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	for _, want := range []string{"AR#p1-00", "AR#p1-24", "AR#p2-00", "AR#p2-01"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "history --all") {
		t.Fatalf("stdout = %q, --all should not hint itself", stdout)
	}
	if got := cursors(); len(got) != 2 || got[0] != "" || got[1] != "cursor-2" {
		t.Fatalf("cursors requested = %v, want [\"\" cursor-2]", got)
	}
}

func TestHistoryShortPageContinuesFollowingCursor(t *testing.T) {
	handler, cursors := newHistoryPaginationHandler(t, map[string]historyPage{
		"":         {items: historyTerminalPage("p1", 2), next: testutil.StringPtr("cursor-2")},
		"cursor-2": {items: historyTerminalPage("p2", 2)},
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	for _, want := range []string{"AR#p1-00", "AR#p1-01", "AR#p2-00", "AR#p2-01"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if got := cursors(); len(got) != 2 || got[0] != "" || got[1] != "cursor-2" {
		t.Fatalf("cursors requested = %v, want [\"\" cursor-2]", got)
	}
}

func TestHistoryFailsWhenPaginationCursorDoesNotAdvance(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeRequestsPage(w, api.RequestsPage{
			Items:      historyTerminalPage("loop", 1),
			NextCursor: testutil.StringPtr("same-cursor"),
		})
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "pagination cursor did not advance") {
		t.Fatalf("stderr = %q, want cursor advance error", h.stderr.String())
	}
}

func TestHistoryJSONAllReturnsEveryOutcomeAndNullNextCursor(t *testing.T) {
	denied := testutil.Summary("AR#denied", "denied", testutil.MustTime("2026-12-01T10:08:00Z"), testutil.WithReasonCode("policy_denied"))
	completed := endedSummary(
		"AR#completed",
		"GRANT#completed",
		"completed",
		testutil.MustTime("2026-12-01T10:07:00Z"),
		testutil.MustTime("2026-12-01T10:07:05Z"),
		testutil.MustTime("2026-12-01T11:00:00Z"),
		testutil.MustTime("2026-12-01T10:30:00Z"),
		"expired",
	)
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "" {
			writeRequestsPage(w, api.RequestsPage{
				Items: []api.RequestSummary{
					denied,
					pendingSummary("AR#pending", testutil.MustTime("2026-12-01T10:06:00Z"), nil),
				},
				NextCursor: testutil.StringPtr("cursor-2"),
			})
			return
		}
		if r.URL.Query().Get("cursor") != "cursor-2" {
			t.Errorf("unexpected cursor %q", r.URL.Query().Get("cursor"))
		}
		writeRequestsPage(w, api.RequestsPage{Items: []api.RequestSummary{completed}})
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--all", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body api.RequestsPage
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q is not valid JSON: %v", h.stdout.String(), err)
	}
	if body.NextCursor != nil {
		t.Fatalf("nextCursor = %v, want null", body.NextCursor)
	}
	if len(body.Items) != 2 || body.Items[0].AccessRequestID != "AR#denied" || body.Items[1].AccessRequestID != "AR#completed" {
		t.Fatalf("items = %+v", body.Items)
	}
	if body.Items[0].ReasonCode != "policy_denied" {
		t.Fatalf("denied item = %+v", body.Items[0])
	}
	promotion := body.Items[1].Promotion
	if promotion == nil || promotion.Status != "completed" || promotion.EndReason != "expired" {
		t.Fatalf("completed item promotion = %+v", promotion)
	}
	if strings.Contains(h.stdout.String(), "reason code:") || strings.Contains(h.stdout.String(), "history --all") {
		t.Fatalf("human text leaked into json stdout: %q", h.stdout.String())
	}
}

func TestHistoryJSONDefaultReportsNextCursor(t *testing.T) {
	items := historyTerminalPage("denied", 25)
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") != "" {
			t.Errorf("default should stop before following cursor: %q", r.RequestURI)
		}
		writeRequestsPage(w, api.RequestsPage{
			Items:      items,
			NextCursor: testutil.StringPtr("cursor-2"),
		})
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body api.RequestsPage
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q: %v", h.stdout.String(), err)
	}
	if len(body.Items) != 25 || body.Items[0].AccessRequestID != "AR#denied-00" {
		t.Fatalf("items = %+v", body.Items)
	}
	if body.NextCursor == nil || *body.NextCursor != "cursor-2" {
		t.Fatalf("nextCursor = %v, want cursor-2", body.NextCursor)
	}
}

func TestHistoryEmptyStateIsClear(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeRequestsPage(w, api.RequestsPage{})
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), "No request history.") {
		t.Fatalf("stdout = %q, want clear empty state", h.stdout.String())
	}
}

func TestHistoryJSONEmptyState(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeRequestsPage(w, api.RequestsPage{})
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body api.RequestsPage
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q: %v", h.stdout.String(), err)
	}
	if body.Items == nil || len(body.Items) != 0 {
		t.Fatalf("items = %#v, want empty array", body.Items)
	}
	if body.NextCursor != nil {
		t.Fatalf("nextCursor = %v, want null", body.NextCursor)
	}
}

func TestHistoryExcludesNonTerminalRequests(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeRequestsPage(w, api.RequestsPage{
			Items: []api.RequestSummary{
				pendingSummary("AR#pending", testutil.MustTime("2026-12-01T10:00:00Z"), nil),
				activeSummary("AR#active", "GRANT#active", testutil.MustTime("2026-12-01T09:00:00Z"), testutil.MustTime("2026-12-01T11:00:00Z")),
			},
		})
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), "No request history.") {
		t.Fatalf("stdout = %q, want clear empty state when only non-terminal requests exist", h.stdout.String())
	}
	if strings.Contains(h.stdout.String(), "AR#pending") || strings.Contains(h.stdout.String(), "AR#active") {
		t.Fatalf("stdout = %q, must not list non-terminal requests", h.stdout.String())
	}
}

func TestHistoryAPIErrorIsClear(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, http.StatusInternalServerError, "internal_error", "The request could not be completed.")
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "could not load history") || !strings.Contains(h.stderr.String(), "could not be completed") {
		t.Fatalf("stderr = %q, want clear history failure", h.stderr.String())
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", h.stdout.String())
	}
}

func TestHistoryNotLoggedIn(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("history")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "not logged in") {
		t.Fatalf("stderr = %q, want not logged in error", h.stderr.String())
	}
}

func TestHistoryRejectsPositionalArguments(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("history", "extra")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "does not accept positional arguments") {
		t.Fatalf("stderr = %q, want usage error", h.stderr.String())
	}
}

func TestHistoryRejectsUnknownFlag(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("history", "--bogus")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "flag provided but not defined") {
		t.Fatalf("stderr = %q, want unknown flag error", h.stderr.String())
	}
}

func TestHistoryForwardsSinceWithinBoundedWindowOnEveryPage(t *testing.T) {
	base, _ := newHistoryPaginationHandler(t, map[string]historyPage{
		"":         {items: historyTerminalPage("p1", 25), next: testutil.StringPtr("cursor-2")},
		"cursor-2": {items: historyTerminalPage("p2", 1)},
	})
	var mu sync.Mutex
	seen := []string{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Query().Get("since"))
		mu.Unlock()
		base.ServeHTTP(w, r)
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--all", "--since", "2026-11-30T01:00:00+01:00", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	mu.Lock()
	got := append([]string(nil), seen...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "2026-11-30T00:00:00Z" || got[1] != "2026-11-30T00:00:00Z" {
		t.Fatalf("since values = %v, want normalized timestamp on both pages", got)
	}
}

func TestHistoryRejectsInvalidSinceWithoutCallingServer(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	h.authenticate()
	code := h.run("history", "--since", "yesterday")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "since must be an RFC3339 timestamp") {
		t.Fatalf("stderr = %q, want since usage error", h.stderr.String())
	}
}

func TestHistoryAllHintDocumentsBoundedWindow(t *testing.T) {
	handler, _ := newHistoryPaginationHandler(t, map[string]historyPage{
		"": {items: historyTerminalPage("p1", 25), next: testutil.StringPtr("cursor-2")},
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("history", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), "past 7 days") {
		t.Fatalf("stdout = %q, want bounded-window hint", h.stdout.String())
	}
}
