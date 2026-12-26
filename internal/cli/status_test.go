package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requeststate"
	"github.com/JITGuard/jitguard-cli/internal/testutil"
)

func TestStatusShowsPendingRequestsThenActivePromotions(t *testing.T) {
	var mu sync.Mutex
	seenStatuses := []string{}
	pending := pendingSummary(
		"AR#pending",
		testutil.MustTime("2026-12-01T09:00:00Z"),
		ptrTime(testutil.MustTime("2026-12-01T17:00:00Z")),
	)
	active := activeSummary(
		"AR#active",
		"GRANT#active",
		testutil.MustTime("2026-12-01T09:00:05Z"),
		testutil.MustTime("2026-12-01T11:30:00Z"),
	)
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		mu.Lock()
		seenStatuses = append(seenStatuses, status)
		mu.Unlock()
		switch status {
		case "pending_approval":
			writeRequestsPage(w, api.RequestsPage{Items: []api.RequestSummary{pending}})
		case "active":
			writeRequestsPage(w, api.RequestsPage{Items: []api.RequestSummary{active}})
		default:
			t.Errorf("unexpected status filter %q", status)
			writeRequestsPage(w, api.RequestsPage{})
		}
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("status", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
	stdout := h.stdout.String()
	for _, want := range []string{
		"AR#pending",
		"Prod (267047063437)",
		"JitGuard-Admin",
		"waiting since 2026-12-01 09:00:00 UTC",
		"approval expiry 2026-12-01 17:00:00 UTC",
		"waiting on approval",
		"GRANT#active",
		"remaining 1h 30m",
		"expires 2026-12-01 11:30:00 UTC",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "2026-12-01 11:00:00 UTC") {
		t.Fatalf("stdout = %q, must not show the requested window as approval expiry", stdout)
	}
	pendingAt := strings.Index(stdout, "Pending Access requests")
	activeAt := strings.Index(stdout, "Active Promotions")
	if pendingAt < 0 || activeAt < 0 || pendingAt > activeAt {
		t.Fatalf("stdout = %q, want pending requests before active Promotions", stdout)
	}
	if strings.Index(stdout, "AR#pending") > activeAt {
		t.Fatalf("stdout = %q, want pending request under pending section", stdout)
	}
	mu.Lock()
	gotStatuses := append([]string(nil), seenStatuses...)
	mu.Unlock()
	if len(gotStatuses) != 2 || gotStatuses[0] != "pending_approval" || gotStatuses[1] != "active" {
		t.Fatalf("status filters = %v, want [pending_approval active]", gotStatuses)
	}
}

func TestStatusJSONOutput(t *testing.T) {
	pending := pendingSummary(
		"AR#pending",
		testutil.MustTime("2026-12-01T09:00:00Z"),
		ptrTime(testutil.MustTime("2026-12-01T17:00:00Z")),
	)
	active := activeSummary(
		"AR#active",
		"GRANT#active",
		testutil.MustTime("2026-12-01T09:00:05Z"),
		testutil.MustTime("2026-12-01T11:30:00Z"),
	)
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") == "active" {
			writeRequestsPage(w, api.RequestsPage{Items: []api.RequestSummary{active}})
			return
		}
		writeRequestsPage(w, api.RequestsPage{Items: []api.RequestSummary{pending}})
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("status", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body requeststate.Status
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout is not valid JSON: %q: %v", h.stdout.String(), err)
	}
	if len(body.PendingRequests) != 1 || body.PendingRequests[0].AccessRequestID != "AR#pending" || body.PendingRequests[0].DisplayState != "pending_approval" {
		t.Fatalf("pendingRequests = %+v", body.PendingRequests)
	}
	expiry := testutil.MustTime("2026-12-01T17:00:00Z")
	if body.PendingRequests[0].ApprovalExpiresAt == nil || !body.PendingRequests[0].ApprovalExpiresAt.Equal(expiry) {
		t.Fatalf("approvalExpiresAt = %v, want %v", body.PendingRequests[0].ApprovalExpiresAt, expiry)
	}
	if len(body.ActivePromotions) != 1 {
		t.Fatalf("activePromotions = %+v", body.ActivePromotions)
	}
	promotion := body.ActivePromotions[0].Promotion
	if promotion == nil || promotion.PromotionID != "GRANT#active" || promotion.Status != "active" {
		t.Fatalf("active promotion = %+v", promotion)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestStatusEmptyStateIsClear(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeRequestsPage(w, api.RequestsPage{})
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("status", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := strings.ToLower(h.stdout.String())
	if !strings.Contains(stdout, "no pending access requests") || !strings.Contains(stdout, "no active promotions") {
		t.Fatalf("stdout = %q, want clear empty state for both sections", h.stdout.String())
	}
}

func TestStatusJSONEmptyState(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeRequestsPage(w, api.RequestsPage{})
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("status", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body requeststate.Status
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q: %v", h.stdout.String(), err)
	}
	if body.PendingRequests == nil || len(body.PendingRequests) != 0 {
		t.Fatalf("pendingRequests = %#v, want empty array", body.PendingRequests)
	}
	if body.ActivePromotions == nil || len(body.ActivePromotions) != 0 {
		t.Fatalf("activePromotions = %#v, want empty array", body.ActivePromotions)
	}
}

func TestStatusPendingWithoutApprovalExpiryShowsPlaceholder(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") == "pending_approval" {
			writeRequestsPage(w, api.RequestsPage{
				Items: []api.RequestSummary{
					pendingSummary("AR#pending", testutil.MustTime("2026-12-01T09:00:00Z"), nil),
				},
			})
			return
		}
		writeRequestsPage(w, api.RequestsPage{})
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("status", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "approval expiry unknown") {
		t.Fatalf("stdout = %q, want placeholder approval expiry", stdout)
	}
	if strings.Contains(stdout, "2026-12-01 11:00:00 UTC") {
		t.Fatalf("stdout = %q, must not derive approval expiry from durationSeconds", stdout)
	}
}

func TestStatusFollowsPaginationForPendingAndActive(t *testing.T) {
	var mu sync.Mutex
	cursors := map[string][]string{}
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		cursor := r.URL.Query().Get("cursor")
		mu.Lock()
		cursors[status] = append(cursors[status], cursor)
		mu.Unlock()
		switch {
		case status == "pending_approval" && cursor == "":
			writeRequestsPage(w, api.RequestsPage{
				Items:      []api.RequestSummary{pendingSummary("AR#pending-1", testutil.MustTime("2026-12-01T09:00:00Z"), nil)},
				NextCursor: testutil.StringPtr("pending-cursor"),
			})
		case status == "pending_approval" && cursor == "pending-cursor":
			writeRequestsPage(w, api.RequestsPage{
				Items: []api.RequestSummary{pendingSummary("AR#pending-2", testutil.MustTime("2026-12-01T08:00:00Z"), nil)},
			})
		case status == "active" && cursor == "":
			writeRequestsPage(w, api.RequestsPage{
				Items:      []api.RequestSummary{activeSummary("AR#active-1", "GRANT#active-1", testutil.MustTime("2026-12-01T09:00:05Z"), testutil.MustTime("2026-12-01T11:30:00Z"))},
				NextCursor: testutil.StringPtr("active-cursor"),
			})
		case status == "active" && cursor == "active-cursor":
			writeRequestsPage(w, api.RequestsPage{
				Items: []api.RequestSummary{activeSummary("AR#active-2", "GRANT#active-2", testutil.MustTime("2026-12-01T09:30:05Z"), testutil.MustTime("2026-12-01T12:00:00Z"))},
			})
		default:
			t.Errorf("unexpected request status=%q cursor=%q", status, cursor)
			writeRequestsPage(w, api.RequestsPage{})
		}
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("status", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	for _, want := range []string{"AR#pending-1", "AR#pending-2", "GRANT#active-1", "GRANT#active-2", "remaining 1h", "remaining 2h"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got := cursors["pending_approval"]; len(got) != 2 || got[0] != "" || got[1] != "pending-cursor" {
		t.Fatalf("pending cursors = %v, want [\"\" pending-cursor]", got)
	}
	if got := cursors["active"]; len(got) != 2 || got[0] != "" || got[1] != "active-cursor" {
		t.Fatalf("active cursors = %v, want [\"\" active-cursor]", got)
	}
}

func TestStatusFailsWhenPaginationCursorDoesNotAdvance(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeRequestsPage(w, api.RequestsPage{
			Items:      []api.RequestSummary{pendingSummary("AR#pending", testutil.MustTime("2026-12-01T09:00:00Z"), nil)},
			NextCursor: testutil.StringPtr("same-cursor"),
		})
	})
	h := newHarness(t, handler)
	h.authenticate()

	code := h.run("status", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "pagination cursor did not advance") {
		t.Fatalf("stderr = %q, want cursor advance error", h.stderr.String())
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", h.stdout.String())
	}
}

func TestStatusJSONVersionWarningStaysOnStderr(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, api.RequestsPage{}, versionHeaders("0.2.0", testVersion))
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("status", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body requeststate.Status
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q, want clean JSON: %v", h.stdout.String(), err)
	}
	if !strings.Contains(h.stderr.String(), "newer JITGuard CLI") || !strings.Contains(h.stderr.String(), "0.2.0") {
		t.Fatalf("stderr = %q, want newer-version warning", h.stderr.String())
	}
	if strings.Contains(h.stdout.String(), "Warning") || strings.Contains(h.stdout.String(), "newer JITGuard CLI") {
		t.Fatalf("stdout = %q, warning leaked into JSON", h.stdout.String())
	}
}

func TestStatus426ExitsUpgradeRequired(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeProblemWithHeaders(w, http.StatusUpgradeRequired, "cli_version_unsupported", "below minimum", versionHeaders("1.2.0", "1.0.0"))
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("status", "--json", "--endpoint", h.server.URL)
	if code != 4 {
		t.Fatalf("exit code = %d, want 4; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "minimum supported version 1.0.0") || !strings.Contains(h.stderr.String(), "Upgrade") {
		t.Fatalf("stderr = %q, want upgrade instruction", h.stderr.String())
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", h.stdout.String())
	}
}

func TestStatusOneSectionEmptyStillRendersTheOther(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") == "active" {
			writeRequestsPage(w, api.RequestsPage{
				Items: []api.RequestSummary{activeSummary("AR#active", "GRANT#active", testutil.MustTime("2026-12-01T09:00:05Z"), testutil.MustTime("2026-12-01T11:30:00Z"))},
			})
			return
		}
		writeRequestsPage(w, api.RequestsPage{})
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("status", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "Pending Access requests:\n  None.") {
		t.Fatalf("stdout = %q, want clear empty pending section", stdout)
	}
	if !strings.Contains(stdout, "GRANT#active") || !strings.Contains(stdout, "remaining 1h 30m") {
		t.Fatalf("stdout = %q, want active promotion", stdout)
	}
}

func TestStatusAPIErrorIsClear(t *testing.T) {
	handler := getRequestsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, http.StatusInternalServerError, "internal_error", "The request could not be completed.")
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("status", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "could not load status") || !strings.Contains(h.stderr.String(), "could not be completed") {
		t.Fatalf("stderr = %q, want clear status load failure", h.stderr.String())
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", h.stdout.String())
	}
}

func TestStatusNotLoggedIn(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server must not be called without stored credentials")
		http.NotFound(w, r)
	})
	h := newHarness(t, handler)
	code := h.run("status", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "not logged in") || !strings.Contains(h.stderr.String(), "jitguard login") {
		t.Fatalf("stderr = %q, want not-logged-in guidance", h.stderr.String())
	}
}

func TestStatusRejectsPositionalArguments(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("server must not be called on usage error")
	}))
	code := h.run("status", "extra")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "does not accept positional arguments") {
		t.Fatalf("stderr = %q, want usage error", h.stderr.String())
	}
}
