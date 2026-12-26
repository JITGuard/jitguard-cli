package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestHistoryListsTerminalOutcomesNewestFirst(t *testing.T) {
	denied := summaryJSON("AR#denied", "denied", "2026-12-01T10:08:00.000Z")
	denied["reasonCode"] = "policy_denied"
	rejected := summaryJSON("AR#rejected", "rejected", "2026-12-01T10:06:00.000Z")
	rejected["reasonCode"] = "management_account_unsupported"
	failed := summaryJSON("AR#failed", "failed", "2026-12-01T10:04:00.000Z")
	failed["reasonCode"] = "sso_error"
	expired := summaryJSON("AR#expired", "expired", "2026-12-01T10:02:00.000Z")
	expired["reasonCode"] = "approval_expired"

	items := []map[string]any{
		activePromotion("AR#active-new", "GRANT#active-new", "2026-12-01T10:10:00.000Z", "2026-12-01T12:10:00.000Z"),
		summaryJSON("AR#pending", "pending_approval", "2026-12-01T10:09:00.000Z"),
		denied,
		endedPromotion("AR#completed", "GRANT#completed", "completed", "2026-12-01T10:07:00.000Z", "2026-12-01T10:07:05.000Z", "2026-12-01T11:00:00.000Z", "2026-12-01T10:30:00.000Z", "expired"),
		rejected,
		endedPromotion("AR#cancelled", "GRANT#cancelled", "cancelled", "2026-12-01T10:05:00.000Z", "2026-12-01T10:05:05.000Z", "2026-12-01T11:00:00.000Z", "2026-12-01T10:15:00.000Z", "cancelled"),
		failed,
		activePromotion("AR#active-old", "GRANT#active-old", "2026-12-01T10:03:00.000Z", "2026-12-01T12:03:00.000Z"),
		expired,
		summaryJSON("AR#checking", "checking", "2026-12-01T10:01:00.000Z"),
		summaryJSON("AR#approved", "approved", "2026-12-01T10:00:00.000Z"),
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/cli/requests" {
			t.Errorf("request = %s %s, want GET /api/v1/cli/requests", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testAccess {
			t.Errorf("Authorization = %q, want bearer token", r.Header.Get("Authorization"))
		}
		if _, present := r.URL.Query()["status"]; present {
			t.Errorf("history must not send a status filter: %q", r.RequestURI)
		}
		writeRequestsPage(w, items, nil)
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

func TestHistoryPaginationAndAllFlag(t *testing.T) {
	terminalPage := func(prefix string, count int, start int) []map[string]any {
		items := make([]map[string]any, 0, count)
		for i := 0; i < count; i++ {
			item := summaryJSON(fmt.Sprintf("AR#%s-%02d", prefix, i), "denied", "2026-12-01T10:00:00.000Z")
			item["reasonCode"] = "policy_denied"
			items = append(items, item)
		}
		return items
	}

	newPaginationHandler := func(t *testing.T, pages map[string]struct {
		items []map[string]any
		next  any
	}) (http.Handler, func() []string) {
		t.Helper()
		var mu sync.Mutex
		seen := []string{}
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cursor := r.URL.Query().Get("cursor")
			mu.Lock()
			seen = append(seen, cursor)
			mu.Unlock()
			page, ok := pages[cursor]
			if !ok {
				t.Errorf("unexpected cursor %q", cursor)
				writeRequestsPage(w, nil, nil)
				return
			}
			writeRequestsPage(w, page.items, page.next)
		})
		return handler, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), seen...)
		}
	}

	t.Run("default stops at recent terminal outcomes and hints --all", func(t *testing.T) {
		handler, cursors := newPaginationHandler(t, map[string]struct {
			items []map[string]any
			next  any
		}{
			"":         {items: terminalPage("p1", 25, 0), next: "cursor-2"},
			"cursor-2": {items: terminalPage("p2", 2, 25), next: nil},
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
	})

	t.Run("all follows nextCursor through every page", func(t *testing.T) {
		handler, cursors := newPaginationHandler(t, map[string]struct {
			items []map[string]any
			next  any
		}{
			"":         {items: terminalPage("p1", 25, 0), next: "cursor-2"},
			"cursor-2": {items: terminalPage("p2", 2, 25), next: nil},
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
	})

	t.Run("short page continues following cursor", func(t *testing.T) {
		handler, cursors := newPaginationHandler(t, map[string]struct {
			items []map[string]any
			next  any
		}{
			"":         {items: terminalPage("p1", 2, 0), next: "cursor-2"},
			"cursor-2": {items: terminalPage("p2", 2, 2), next: nil},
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
	})
}

func TestHistoryJSONOutput(t *testing.T) {
	t.Run("all returns every terminal outcome and null nextCursor", func(t *testing.T) {
		denied := summaryJSON("AR#denied", "denied", "2026-12-01T10:08:00.000Z")
		denied["reasonCode"] = "policy_denied"
		completed := endedPromotion("AR#completed", "GRANT#completed", "completed", "2026-12-01T10:07:00.000Z", "2026-12-01T10:07:05.000Z", "2026-12-01T11:00:00.000Z", "2026-12-01T10:30:00.000Z", "expired")
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("cursor") == "" {
				writeRequestsPage(w, []map[string]any{denied, summaryJSON("AR#pending", "pending_approval", "2026-12-01T10:06:00.000Z")}, "cursor-2")
				return
			}
			if r.URL.Query().Get("cursor") != "cursor-2" {
				t.Errorf("unexpected cursor %q", r.URL.Query().Get("cursor"))
			}
			writeRequestsPage(w, []map[string]any{completed}, nil)
		})
		h := newHarness(t, handler)
		h.authenticate()
		code := h.run("history", "--all", "--json", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		var body struct {
			Items      []map[string]any `json:"items"`
			NextCursor any              `json:"nextCursor"`
		}
		if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
			t.Fatalf("stdout = %q is not valid JSON: %v", h.stdout.String(), err)
		}
		if body.NextCursor != nil {
			t.Fatalf("nextCursor = %v, want null", body.NextCursor)
		}
		if len(body.Items) != 2 || body.Items[0]["accessRequestId"] != "AR#denied" || body.Items[1]["accessRequestId"] != "AR#completed" {
			t.Fatalf("items = %v", body.Items)
		}
		if body.Items[0]["reasonCode"] != "policy_denied" {
			t.Fatalf("denied item = %v", body.Items[0])
		}
		promotion, ok := body.Items[1]["promotion"].(map[string]any)
		if !ok || promotion["status"] != "completed" || promotion["endReason"] != "expired" {
			t.Fatalf("completed item promotion = %v", body.Items[1]["promotion"])
		}
		if strings.Contains(h.stdout.String(), "reason code:") || strings.Contains(h.stdout.String(), "history --all") {
			t.Fatalf("human text leaked into json stdout: %q", h.stdout.String())
		}
	})

	t.Run("default reports nextCursor once recent outcomes are filled", func(t *testing.T) {
		items := make([]map[string]any, 0, 25)
		for i := 0; i < 25; i++ {
			denied := summaryJSON(fmt.Sprintf("AR#denied-%02d", i), "denied", "2026-12-01T10:08:00.000Z")
			denied["reasonCode"] = "policy_denied"
			items = append(items, denied)
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("cursor") != "" {
				t.Errorf("default should stop before following cursor: %q", r.RequestURI)
			}
			writeRequestsPage(w, items, "cursor-2")
		})
		h := newHarness(t, handler)
		h.authenticate()
		code := h.run("history", "--json", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		var body struct {
			Items      []map[string]any `json:"items"`
			NextCursor *string          `json:"nextCursor"`
		}
		if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
			t.Fatalf("stdout = %q: %v", h.stdout.String(), err)
		}
		if len(body.Items) != 25 || body.Items[0]["accessRequestId"] != "AR#denied-00" {
			t.Fatalf("items = %v", body.Items)
		}
		if body.NextCursor == nil || *body.NextCursor != "cursor-2" {
			t.Fatalf("nextCursor = %v, want cursor-2", body.NextCursor)
		}
	})
}

func TestHistoryEmptyState(t *testing.T) {
	t.Run("no requests at all", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeRequestsPage(w, nil, nil)
		}))
		h.authenticate()
		code := h.run("history", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stdout.String(), "No request history.") {
			t.Fatalf("stdout = %q, want clear empty state", h.stdout.String())
		}
		code = h.run("history", "--json", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("json exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		raw := strings.TrimSpace(h.stdout.String())
		if !strings.Contains(raw, `"items":[]`) || !strings.Contains(raw, `"nextCursor":null`) {
			t.Fatalf("json stdout = %q, want empty items and null cursor", raw)
		}
	})

	t.Run("only non-terminal requests", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeRequestsPage(w, []map[string]any{
				summaryJSON("AR#pending", "pending_approval", "2026-12-01T10:00:00.000Z"),
				activePromotion("AR#active", "GRANT#active", "2026-12-01T09:00:00.000Z", "2026-12-01T11:00:00.000Z"),
			}, nil)
		}))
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
	})
}

func TestHistoryErrorsAndUsage(t *testing.T) {
	t.Run("api failure", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeProblem(w, http.StatusInternalServerError, "internal_error", "The request could not be completed.")
		}))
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
	})

	t.Run("not logged in", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("server must not be called without credentials")
		}))
		code := h.run("history")
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "not logged in") {
			t.Fatalf("stderr = %q, want not logged in error", h.stderr.String())
		}
	})

	t.Run("positional argument", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("server must not be called on usage error")
		}))
		code := h.run("history", "extra")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "does not accept positional arguments") {
			t.Fatalf("stderr = %q, want usage error", h.stderr.String())
		}
	})

	t.Run("unknown flag", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("server must not be called on usage error")
		}))
		code := h.run("history", "--bogus")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "flag provided but not defined") {
			t.Fatalf("stderr = %q, want unknown flag error", h.stderr.String())
		}
	})
}
