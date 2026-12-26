package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestShowRendersRequestAcrossLifecycle(t *testing.T) {
	tests := []struct {
		name         string
		displayState string
		build        func() map[string]any
		want         []string
	}{
		{
			name:         "checking",
			displayState: "checking",
			build: func() map[string]any {
				return detailJSON("AR#life", "checking", "2026-12-01T09:00:00.000Z")
			},
			want: []string{"checking", "waiting for evaluation"},
		},
		{
			name:         "pending approval",
			displayState: "pending_approval",
			build: func() map[string]any {
				item := detailJSON("AR#life", "pending_approval", "2026-12-01T09:00:00.000Z")
				item["approvalId"] = "approval-1"
				return item
			},
			want: []string{"pending approval", "waiting on approval", "Approval: approval-1", "Expires: 2026-12-01 11:00:00 UTC"},
		},
		{
			name:         "approved awaiting grant",
			displayState: "approved",
			build: func() map[string]any {
				return detailJSON("AR#life", "approved", "2026-12-01T09:00:00.000Z")
			},
			want: []string{"approved", "awaiting grant"},
		},
		{
			name:         "granted active promotion",
			displayState: "granted",
			build: func() map[string]any {
				item := detailJSON("AR#life", "granted", "2026-12-01T09:00:00.000Z")
				item["promotionId"] = "GRANT#life"
				item["promotion"] = map[string]any{
					"promotionId": "GRANT#life",
					"status":      "active",
					"startedAt":   "2026-12-01T09:00:05.000Z",
					"expiresAt":   "2026-12-01T11:30:00.000Z",
				}
				return item
			},
			want: []string{"granted", "Promotion: GRANT#life", "Status: active", "Expires: 2026-12-01 11:30:00 UTC"},
		},
		{
			name:         "ended completed promotion",
			displayState: "granted",
			build: func() map[string]any {
				item := detailJSON("AR#life", "granted", "2026-12-01T09:00:00.000Z")
				item["promotionId"] = "GRANT#life"
				item["promotion"] = map[string]any{
					"promotionId": "GRANT#life",
					"status":      "completed",
					"startedAt":   "2026-12-01T09:00:05.000Z",
					"expiresAt":   "2026-12-01T11:30:00.000Z",
					"endedAt":     "2026-12-01T10:30:00.000Z",
					"endReason":   "expired",
				}
				return item
			},
			want: []string{"ended", "Status: completed", "Ended: 2026-12-01 10:30:00 UTC", "Reason code: expired"},
		},
		{
			name:         "ended cancelled promotion",
			displayState: "granted",
			build: func() map[string]any {
				item := detailJSON("AR#life", "granted", "2026-12-01T09:00:00.000Z")
				item["promotionId"] = "GRANT#life"
				item["promotion"] = map[string]any{
					"promotionId": "GRANT#life",
					"status":      "cancelled",
					"startedAt":   "2026-12-01T09:00:05.000Z",
					"endedAt":     "2026-12-01T09:20:00.000Z",
					"endReason":   "cancelled",
				}
				return item
			},
			want: []string{"ended", "Status: cancelled", "Reason code: cancelled"},
		},
		{
			name:         "denied",
			displayState: "denied",
			build: func() map[string]any {
				item := detailJSON("AR#life", "denied", "2026-12-01T09:00:00.000Z")
				item["reasonCode"] = "policy_denied"
				item["resolvedAt"] = "2026-12-01T09:00:01.000Z"
				return item
			},
			want: []string{"denied", "Outcome: denied", "Reason code: policy_denied"},
		},
		{
			name:         "rejected",
			displayState: "rejected",
			build: func() map[string]any {
				item := detailJSON("AR#life", "rejected", "2026-12-01T09:00:00.000Z")
				item["reasonCode"] = "management_account_unsupported"
				return item
			},
			want: []string{"rejected", "Outcome: rejected", "Reason code: management_account_unsupported"},
		},
		{
			name:         "failed",
			displayState: "failed",
			build: func() map[string]any {
				item := detailJSON("AR#life", "failed", "2026-12-01T09:00:00.000Z")
				item["reasonCode"] = "sso_error"
				return item
			},
			want: []string{"failed", "Outcome: failed", "Reason code: sso_error"},
		},
		{
			name:         "expired",
			displayState: "expired",
			build: func() map[string]any {
				item := detailJSON("AR#life", "expired", "2026-12-01T09:00:00.000Z")
				item["reasonCode"] = "approval_expired"
				return item
			},
			want: []string{"expired", "Outcome: expired", "Reason code: approval_expired"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := tt.build()
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("method = %s, want GET", r.Method)
				}
				if r.Header.Get("Authorization") != "Bearer "+testAccess {
					t.Errorf("Authorization = %q, want bearer token", r.Header.Get("Authorization"))
				}
				if r.URL.Path != "/api/v1/cli/requests/AR#life" {
					t.Errorf("path = %q, want /api/v1/cli/requests/AR#life", r.URL.Path)
				}
				if !strings.Contains(r.RequestURI, "AR%23life") {
					t.Errorf("RequestURI = %q, want escaped AR%%23life", r.RequestURI)
				}
				if _, present := r.URL.Query()["waitSeconds"]; present {
					t.Errorf("show must not send waitSeconds: %q", r.RequestURI)
				}
				writeJSON(w, http.StatusOK, body, nil)
			})
			h := newHarness(t, handler)
			h.authenticate()
			code := h.run("show", "AR#life", "--endpoint", h.server.URL)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
			}
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", h.stderr.String())
			}
			stdout := h.stdout.String()
			for _, want := range append([]string{
				"AR#life",
				"Prod (267047063437)",
				"JitGuard-Admin",
				"Requester: ada@example.com",
				"Requested: 2026-12-01 09:00:00 UTC",
				"Duration: 2h",
				"Reason: incident response",
			}, tt.want...) {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
				}
			}
		})
	}
}

func TestShowJSONOutputMatchesContract(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		item := detailJSON("AR#life", "granted", "2026-12-01T09:00:00.000Z")
		item["requesterDisplayName"] = "Ada Lovelace"
		item["promotionId"] = "GRANT#life"
		item["promotion"] = map[string]any{
			"promotionId": "GRANT#life",
			"status":      "cancelled",
			"startedAt":   "2026-12-01T09:00:05.000Z",
			"endedAt":     "2026-12-01T09:20:00.000Z",
			"endReason":   "cancelled",
		}
		writeJSON(w, http.StatusOK, item, nil)
	})
	h := newHarness(t, handler)
	h.authenticate()
	// Flags after the positional id are accepted too.
	code := h.run("show", "AR#life", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body map[string]any
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q is not valid JSON: %v", h.stdout.String(), err)
	}
	if body["accessRequestId"] != "AR#life" || body["displayState"] != "granted" || body["requesterDisplayName"] != "Ada Lovelace" {
		t.Fatalf("json body = %v", body)
	}
	promotion, ok := body["promotion"].(map[string]any)
	if !ok || promotion["status"] != "cancelled" || promotion["endReason"] != "cancelled" {
		t.Fatalf("promotion json = %v", body["promotion"])
	}
	if h.stdout.String() == "" || strings.Contains(h.stdout.String(), "Access request AR#life\n") {
		t.Fatalf("json stdout = %q, want only JSON", h.stdout.String())
	}
}

func TestShowUnknownAndForeignIDsFailClearly(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, http.StatusNotFound, "not_found", "Access request not found.")
	})
	h := newHarness(t, handler)
	h.authenticate()
	for _, id := range []string{"AR#unknown", "AR#someone-elses"} {
		code := h.run("show", id, "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("show %s exit code = %d, want 1; stderr=%q", id, code, h.stderr.String())
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, id) || !strings.Contains(stderr, "was not found") {
			t.Fatalf("show %s stderr = %q, want clear not-found error", id, stderr)
		}
		if h.stdout.Len() != 0 {
			t.Fatalf("show %s stdout = %q, want empty", id, h.stdout.String())
		}
	}
}

func TestShowAPIAndUsageErrors(t *testing.T) {
	t.Run("api failure", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeProblem(w, http.StatusServiceUnavailable, "service_unavailable", "Try again shortly.")
		})
		h := newHarness(t, handler)
		h.authenticate()
		code := h.run("show", "AR#evt-1", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "could not load access request AR#evt-1") || !strings.Contains(h.stderr.String(), "Try again shortly.") {
			t.Fatalf("stderr = %q, want clear API failure", h.stderr.String())
		}
	})

	t.Run("missing id", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("server must not be called on usage error")
		}))
		code := h.run("show")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "show requires exactly one access request id") {
			t.Fatalf("stderr = %q, want usage error", h.stderr.String())
		}
	})

	t.Run("extra args", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("server must not be called on usage error")
		}))
		code := h.run("show", "AR#one", "extra")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "show requires exactly one access request id") {
			t.Fatalf("stderr = %q, want usage error", h.stderr.String())
		}
	})
}
