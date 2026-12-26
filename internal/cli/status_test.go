package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestStatusShowsPendingRequestsThenActivePromotions(t *testing.T) {
	var mu sync.Mutex
	seenStatuses := []string{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/cli/requests" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer "+testAccess {
			t.Errorf("Authorization = %q, want bearer access token", r.Header.Get("Authorization"))
		}
		status := r.URL.Query().Get("status")
		mu.Lock()
		seenStatuses = append(seenStatuses, status)
		mu.Unlock()
		switch status {
		case "pending_approval":
			writeRequestsPage(w, []map[string]any{
				summaryJSON("AR#pending", "pending_approval", "2026-12-01T09:00:00.000Z"),
			}, nil)
		case "active":
			writeRequestsPage(w, []map[string]any{
				activePromotion("AR#active", "GRANT#active", "2026-12-01T09:00:05.000Z", "2026-12-01T11:30:00.000Z"),
			}, nil)
		default:
			t.Errorf("unexpected status filter %q", status)
			writeRequestsPage(w, nil, nil)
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
		"expires 2026-12-01 11:00:00 UTC",
		"waiting on approval",
		"GRANT#active",
		"remaining 1h 30m",
		"expires 2026-12-01 11:30:00 UTC",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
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

	t.Run("json output", func(t *testing.T) {
		h.stdout.Reset()
		h.stderr.Reset()
		code := h.run("--json", "status", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		var body struct {
			PendingRequests  []map[string]any `json:"pendingRequests"`
			ActivePromotions []map[string]any `json:"activePromotions"`
		}
		if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
			t.Fatalf("stdout is not valid JSON: %q: %v", h.stdout.String(), err)
		}
		if len(body.PendingRequests) != 1 || body.PendingRequests[0]["accessRequestId"] != "AR#pending" || body.PendingRequests[0]["displayState"] != "pending_approval" {
			t.Fatalf("pendingRequests = %v", body.PendingRequests)
		}
		if len(body.ActivePromotions) != 1 {
			t.Fatalf("activePromotions = %v", body.ActivePromotions)
		}
		promotion, ok := body.ActivePromotions[0]["promotion"].(map[string]any)
		if !ok || promotion["promotionId"] != "GRANT#active" || promotion["status"] != "active" {
			t.Fatalf("active promotion = %v", body.ActivePromotions[0])
		}
		if h.stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want empty", h.stderr.String())
		}
	})
}

func TestStatusEmptyStateIsClear(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeRequestsPage(w, nil, nil)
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

	code = h.run("--json", "status", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("json exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	raw := strings.TrimSpace(h.stdout.String())
	if !strings.Contains(raw, `"pendingRequests":[]`) || !strings.Contains(raw, `"activePromotions":[]`) {
		t.Fatalf("json stdout = %q, want empty arrays", raw)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("json stdout = %q: %v", raw, err)
	}
}

func TestStatusFollowsPaginationForPendingAndActive(t *testing.T) {
	var mu sync.Mutex
	cursors := map[string][]string{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		cursor := r.URL.Query().Get("cursor")
		mu.Lock()
		cursors[status] = append(cursors[status], cursor)
		mu.Unlock()
		switch {
		case status == "pending_approval" && cursor == "":
			writeRequestsPage(w, []map[string]any{
				summaryJSON("AR#pending-1", "pending_approval", "2026-12-01T09:00:00.000Z"),
			}, "pending-cursor")
		case status == "pending_approval" && cursor == "pending-cursor":
			writeRequestsPage(w, []map[string]any{
				summaryJSON("AR#pending-2", "pending_approval", "2026-12-01T08:00:00.000Z"),
			}, nil)
		case status == "active" && cursor == "":
			writeRequestsPage(w, []map[string]any{
				activePromotion("AR#active-1", "GRANT#active-1", "2026-12-01T09:00:05.000Z", "2026-12-01T11:30:00.000Z"),
			}, "active-cursor")
		case status == "active" && cursor == "active-cursor":
			writeRequestsPage(w, []map[string]any{
				activePromotion("AR#active-2", "GRANT#active-2", "2026-12-01T09:30:05.000Z", "2026-12-01T12:00:00.000Z"),
			}, nil)
		default:
			t.Errorf("unexpected request status=%q cursor=%q", status, cursor)
			writeRequestsPage(w, nil, nil)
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

func TestStatusJSONKeepsVersionWarningOnStderrAndRefuses426(t *testing.T) {
	t.Run("version warning stays on stderr", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "nextCursor": nil}, map[string]string{
				"X-JitGuard-CLI-Latest-Version":  "0.2.0",
				"X-JitGuard-CLI-Minimum-Version": testVersion,
			})
		})
		h := newHarness(t, handler)
		h.authenticate()
		code := h.run("status", "--json", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		var body map[string]any
		if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
			t.Fatalf("stdout = %q, want clean JSON: %v", h.stdout.String(), err)
		}
		if !strings.Contains(h.stderr.String(), "newer JITGuard CLI") || !strings.Contains(h.stderr.String(), "0.2.0") {
			t.Fatalf("stderr = %q, want newer-version warning", h.stderr.String())
		}
		if strings.Contains(h.stdout.String(), "Warning") || strings.Contains(h.stdout.String(), "newer JITGuard CLI") {
			t.Fatalf("stdout = %q, warning leaked into JSON", h.stdout.String())
		}
	})

	t.Run("426 exits upgrade required", func(t *testing.T) {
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
	})
}

func TestStatusOneSectionEmptyStillRendersTheOther(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") == "active" {
			writeRequestsPage(w, []map[string]any{
				activePromotion("AR#active", "GRANT#active", "2026-12-01T09:00:05.000Z", "2026-12-01T11:30:00.000Z"),
			}, nil)
			return
		}
		writeRequestsPage(w, nil, nil)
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

func TestStatusErrorsAreClearAndNonZero(t *testing.T) {
	t.Run("api failure", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	})

	t.Run("not logged in", func(t *testing.T) {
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
	})

	t.Run("positional argument", func(t *testing.T) {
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
	})
}
