package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func approvalItem(approvalID, accountID, accountName, permissionSetArn, permissionSetName, requesterEmail, requesterDisplayName, reason, requestedAt, expiresAt string) map[string]any {
	item := map[string]any{
		"approvalId":        approvalID,
		"accountId":         accountID,
		"accountName":       accountName,
		"permissionSetArn":  permissionSetArn,
		"permissionSetName": permissionSetName,
		"requesterEmail":    requesterEmail,
		"reason":            reason,
		"requestedAt":       requestedAt,
		"durationSeconds":   3600,
	}
	if requesterDisplayName != "" {
		item["requesterDisplayName"] = requesterDisplayName
	}
	if expiresAt != "" {
		item["expiresAt"] = expiresAt
	}
	return item
}

func TestApprovalsListsPendingRequests(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/cli/approvals" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"approvals": []any{
				approvalItem(
					"request-1", "267047063437", "the_wilmotts",
					"arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin", "JitGuard-Admin",
					"requester@test.com", "Requester",
					"incident response", "2026-12-01T09:00:00.000Z", "2026-12-01T21:00:00.000Z",
				),
				approvalItem(
					"request-2", "111122223333", "prod-account",
					"arn:aws:sso:::permissionSet/ssoins-itest/ps-readonly", "ReadOnly",
					"other@test.com", "", "planned migration", "2026-12-01T08:30:00.000Z", "2026-12-01T20:30:00.000Z",
				),
			},
		}, nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("approvals", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	methods, paths, _, _, auths, bodies, _ := rec.snapshot()
	if len(methods) != 1 || methods[0] != http.MethodGet || paths[0] != "/api/v1/cli/approvals" {
		t.Fatalf("requests = %v %v, want one GET /api/v1/cli/approvals", methods, paths)
	}
	if auths[0] != "Bearer "+testAccess {
		t.Fatalf("Authorization = %q, want bearer token", auths[0])
	}
	if len(bodies[0]) != 0 {
		t.Fatalf("GET body = %q, want empty", bodies[0])
	}
	stdout := h.stdout.String()
	for _, want := range []string{
		"Pending approvals (2)",
		"request-1", "the_wilmotts", "267047063437", "JitGuard-Admin",
		"arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
		"requester@test.com", "Requester", "incident response",
		"2026-12-01T09:00:00.000Z", "2026-12-01T21:00:00.000Z",
		"request-2", "prod-account", "other@test.com", "planned migration",
		"2026-12-01T08:30:00.000Z", "2026-12-01T20:30:00.000Z",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestApprovalsEmptyState(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"approvals": []any{}}, nil)
	})

	t.Run("human", func(t *testing.T) {
		h := newHarness(t, handler)
		seedSession(t, h)
		code := h.run("approvals", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		if got := strings.TrimSpace(h.stdout.String()); got != "No pending approvals." {
			t.Fatalf("stdout = %q, want clear empty state", got)
		}
	})

	t.Run("json", func(t *testing.T) {
		h := newHarness(t, handler)
		seedSession(t, h)
		code := h.run("approvals", "--json", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		raw := strings.TrimSpace(h.stdout.String())
		if strings.Contains(raw, `"approvals":null`) {
			t.Fatalf("stdout = %q, want empty array not null", raw)
		}
		var result struct {
			Event     string           `json:"event"`
			Count     int              `json:"count"`
			Approvals []map[string]any `json:"approvals"`
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatalf("stdout = %q, want JSON: %v", raw, err)
		}
		if result.Event != "approvals" || result.Count != 0 || result.Approvals == nil || len(result.Approvals) != 0 {
			t.Fatalf("approvals JSON = %+v, want approvals event with empty array", result)
		}
	})
}

func TestApprovalsJSONOutput(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"approvals": []any{
				approvalItem(
					"request-1", "267047063437", "the_wilmotts",
					"arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin", "JitGuard-Admin",
					"requester@test.com", "Requester",
					"incident response", "2026-12-01T09:00:00.000Z", "2026-12-01T21:00:00.000Z",
				),
			},
		}, nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("approvals", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var result struct {
		Event     string           `json:"event"`
		Count     int              `json:"count"`
		Approvals []map[string]any `json:"approvals"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(h.stdout.String())), &result); err != nil {
		t.Fatalf("stdout = %q, want JSON: %v", h.stdout.String(), err)
	}
	if result.Event != "approvals" || result.Count != 1 || len(result.Approvals) != 1 {
		t.Fatalf("approvals JSON = %+v", result)
	}
	item := result.Approvals[0]
	for key, want := range map[string]any{
		"approvalId":           "request-1",
		"accountId":            "267047063437",
		"accountName":          "the_wilmotts",
		"permissionSetArn":     "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
		"permissionSetName":    "JitGuard-Admin",
		"requesterEmail":       "requester@test.com",
		"requesterDisplayName": "Requester",
		"reason":               "incident response",
		"requestedAt":          "2026-12-01T09:00:00.000Z",
		"expiresAt":            "2026-12-01T21:00:00.000Z",
		"durationSeconds":      float64(3600),
	} {
		if item[key] != want {
			t.Fatalf("approval[%q] = %v, want %v (item=%v)", key, item[key], want, item)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestApprovalsSurfacesAPIFailure(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeProblem(w, http.StatusInternalServerError, "internal_error", "The approvals could not be loaded.")
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("approvals", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if rec.count() != 1 {
		t.Fatalf("server calls = %d, want 1", rec.count())
	}
	if !strings.Contains(h.stderr.String(), "The approvals could not be loaded.") {
		t.Fatalf("stderr = %q, want API detail", h.stderr.String())
	}
}

func TestApproveAndDenySubmitDecision(t *testing.T) {
	cases := []struct {
		verb     string
		decision string
	}{
		{"approve", "approved"},
		{"deny", "denied"},
	}
	for _, tc := range cases {
		t.Run(tc.verb, func(t *testing.T) {
			rec := &actionRecorder{}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.record(r)
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/cli/approvals/request-1/decision" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			code := h.run(tc.verb, "--endpoint", h.server.URL, "request-1")
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			methods, paths, _, keys, auths, bodies, _ := rec.snapshot()
			if len(methods) != 1 || methods[0] != http.MethodPost || paths[0] != "/api/v1/cli/approvals/request-1/decision" {
				t.Fatalf("requests = %v %v, want one POST decision", methods, paths)
			}
			if auths[0] != "Bearer "+testAccess {
				t.Fatalf("Authorization = %q, want bearer token", auths[0])
			}
			if keys[0] == "" || len(keys[0]) > 256 {
				t.Fatalf("Idempotency-Key = %q, want 1-256 characters", keys[0])
			}
			body := decodeJSONBody(t, bodies[0])
			if len(body) != 1 || body["decision"] != tc.decision {
				t.Fatalf("decision body = %v, want {decision:%s}", body, tc.decision)
			}
			stdout := h.stdout.String()
			for _, want := range []string{"request-1", tc.decision, "accepted", "asynchronously"} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
				}
			}
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", h.stderr.String())
			}
		})
	}
}

func TestApproveAndDenyJSONOutput(t *testing.T) {
	for _, tc := range []struct {
		verb     string
		decision string
	}{
		{"approve", "approved"},
		{"deny", "denied"},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			code := h.run(tc.verb, "--json", "--endpoint", h.server.URL, "request-1")
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
			}
			var result map[string]any
			if err := json.Unmarshal([]byte(strings.TrimSpace(h.stdout.String())), &result); err != nil {
				t.Fatalf("stdout = %q, want JSON: %v", h.stdout.String(), err)
			}
			if result["event"] != "approval_decision_submitted" || result["approvalId"] != "request-1" || result["decision"] != tc.decision || result["state"] != "accepted" {
				t.Fatalf("decision JSON = %v", result)
			}
			if next, _ := result["next"].(string); !strings.Contains(next, "asynchronously") {
				t.Fatalf("next = %q, want async explanation", next)
			}
		})
	}
}

func TestApprovalDecisionEscapesApprovalID(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("approve", "--endpoint", h.server.URL, "approval#1")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	_, paths, escaped, _, _, _, _ := rec.snapshot()
	if paths[0] != "/api/v1/cli/approvals/approval#1/decision" || escaped[0] != "/api/v1/cli/approvals/approval%231/decision" {
		t.Fatalf("path = %q escaped = %q, want escaped approval id", paths[0], escaped[0])
	}
}

func TestApprovalDecisionSurfacesRefusals(t *testing.T) {
	cases := []struct {
		name       string
		verb       string
		status     int
		code       string
		detail     string
		wantStderr []string
	}{
		{
			name:       "unknown approval",
			verb:       "approve",
			status:     http.StatusNotFound,
			code:       "approval_not_found",
			detail:     "The approval request was not found.",
			wantStderr: []string{"approval request request-1", "The approval request was not found."},
		},
		{
			name:       "not approver",
			verb:       "approve",
			status:     http.StatusForbidden,
			code:       "not_approver",
			detail:     "You are not an approver for this approval request.",
			wantStderr: []string{"approval request request-1", "You are not an approver for this approval request."},
		},
		{
			name:       "self approval",
			verb:       "deny",
			status:     http.StatusForbidden,
			code:       "not_approver",
			detail:     "You cannot decide your own access request.",
			wantStderr: []string{"approval request request-1", "You cannot decide your own access request."},
		},
		{
			name:       "already decided or expired",
			verb:       "deny",
			status:     http.StatusConflict,
			code:       "approval_not_pending",
			detail:     "Only pending approval requests can be decided.",
			wantStderr: []string{"approval request request-1", "Only pending approval requests can be decided.", "decided", "expired"},
		},
		{
			name:       "idempotency conflict",
			verb:       "approve",
			status:     http.StatusConflict,
			code:       "idempotency_conflict",
			detail:     "This Idempotency-Key was already used with a different request body.",
			wantStderr: []string{"approval request request-1", "idempotency"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &actionRecorder{}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.record(r)
				writeProblem(w, tc.status, tc.code, tc.detail)
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			code := h.run(tc.verb, "--endpoint", h.server.URL, "request-1")
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			if rec.count() != 1 {
				t.Fatalf("server calls = %d, want 1 (no retry on refusal)", rec.count())
			}
			if h.stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty on refusal", h.stdout.String())
			}
			stderr := h.stderr.String()
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
				}
			}
		})
	}
}

func TestApprovalDecisionRetries503WithSameKeyAndBody(t *testing.T) {
	rec := &actionRecorder{}
	var mu sync.Mutex
	calls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call == 1 {
			w.Header().Set("Retry-After", "2")
			writeProblem(w, http.StatusServiceUnavailable, "publish_failed", "The approval decision could not be submitted. Retry the request with the same Idempotency-Key.")
			return
		}
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("approve", "--endpoint", h.server.URL, "request-1")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	_, _, _, keys, _, bodies, _ := rec.snapshot()
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("Idempotency-Keys = %v, want same key on retry", keys)
	}
	if len(bodies) != 2 || string(bodies[0]) != string(bodies[1]) {
		t.Fatalf("bodies = %q, want identical bytes", bodies)
	}
	if sleeps := h.sleeper.durations(); len(sleeps) != 1 || sleeps[0] != 2*time.Second {
		t.Fatalf("sleeps = %v, want [2s]", sleeps)
	}
}

func TestApproveDenyAndApprovalsUsageErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"approve missing id", []string{"approve"}, "approvalId"},
		{"approve extra arg", []string{"approve", "request-1", "extra"}, "at most one approvalId"},
		{"deny missing id", []string{"deny"}, "approvalId"},
		{"deny extra arg", []string{"deny", "request-1", "extra"}, "at most one approvalId"},
		{"approvals extra arg", []string{"approvals", "extra"}, "does not accept positional arguments"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("server must not be called on usage error: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			args := append(append([]string{}, tc.args...), "--endpoint", h.server.URL)
			code := h.run(args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			if !strings.Contains(h.stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want %q", h.stderr.String(), tc.want)
			}
		})
	}
}

func TestApprovalsNotLoggedInDoesNotCallAPI(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server must not be called without stored credentials: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})
	h := newHarness(t, handler)
	code := h.run("approvals", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "jitguard login") {
		t.Fatalf("stderr = %q, want login instruction", h.stderr.String())
	}
}
