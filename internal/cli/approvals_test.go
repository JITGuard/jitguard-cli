package cli_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

func pendingApprovalFixture() api.Approval {
	return api.Approval{
		ApprovalID: "request-1",
		AccountPermissionSet: api.AccountPermissionSet{
			AccountID:         "267047063437",
			AccountName:       "the_wilmotts",
			PermissionSetArn:  "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin",
			PermissionSetName: "JitGuard-Admin",
		},
		RequesterEmail:       "requester@test.com",
		RequesterDisplayName: "Requester",
		Reason:               "incident response",
		RequestedAt:          "2026-12-01T09:00:00.000Z",
		ExpiresAt:            "2026-12-01T21:00:00.000Z",
		DurationSeconds:      3600,
	}
}

type approvalsEvent struct {
	Event     string         `json:"event"`
	Count     int            `json:"count"`
	Approvals []api.Approval `json:"approvals"`
}

type approvalDecisionEvent struct {
	Event      string               `json:"event"`
	ApprovalID string               `json:"approvalId"`
	Decision   api.ApprovalDecision `json:"decision"`
	State      string               `json:"state"`
	Next       string               `json:"next"`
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
		writeJSON(w, http.StatusOK, api.ApprovalsResponse{
			Approvals: []api.Approval{
				pendingApprovalFixture(),
				{
					ApprovalID: "request-2",
					AccountPermissionSet: api.AccountPermissionSet{
						AccountID:         "111122223333",
						AccountName:       "prod-account",
						PermissionSetArn:  "arn:aws:sso:::permissionSet/ssoins-itest/ps-readonly",
						PermissionSetName: "ReadOnly",
					},
					RequesterEmail:  "other@test.com",
					Reason:          "planned migration",
					RequestedAt:     "2026-12-01T08:30:00.000Z",
					ExpiresAt:       "2026-12-01T20:30:00.000Z",
					DurationSeconds: 3600,
				},
			},
		}, nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("approvals", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 1 || requests[0].Method != http.MethodGet || requests[0].Path != "/api/v1/cli/approvals" {
		t.Fatalf("requests = %+v, want one GET /api/v1/cli/approvals", requests)
	}
	if requests[0].Authorization != "Bearer "+testAccess {
		t.Fatalf("Authorization = %q, want bearer token", requests[0].Authorization)
	}
	if len(requests[0].Body) != 0 {
		t.Fatalf("GET body = %q, want empty", requests[0].Body)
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
		writeJSON(w, http.StatusOK, api.ApprovalsResponse{Approvals: []api.Approval{}}, nil)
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
		result := decodeJSON[approvalsEvent](t, []byte(raw))
		if result.Event != "approvals" || result.Count != 0 || result.Approvals == nil || len(result.Approvals) != 0 {
			t.Fatalf("approvals JSON = %+v, want approvals event with empty array", result)
		}
	})
}

func TestApprovalsJSONOutput(t *testing.T) {
	want := pendingApprovalFixture()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, api.ApprovalsResponse{Approvals: []api.Approval{want}}, nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("approvals", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	result := decodeJSON[approvalsEvent](t, []byte(strings.TrimSpace(h.stdout.String())))
	if result.Event != "approvals" || result.Count != 1 || len(result.Approvals) != 1 {
		t.Fatalf("approvals JSON = %+v", result)
	}
	if result.Approvals[0] != want {
		t.Fatalf("approval = %+v, want %+v", result.Approvals[0], want)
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
		decision api.ApprovalDecision
	}{
		{"approve", api.ApprovalDecisionApproved},
		{"deny", api.ApprovalDecisionDenied},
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
			h.keys.set("key-" + tc.verb)
			seedSession(t, h)
			code := h.run(tc.verb, "--endpoint", h.server.URL, "request-1")
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			requests := rec.snapshot()
			if len(requests) != 1 || requests[0].Method != http.MethodPost || requests[0].Path != "/api/v1/cli/approvals/request-1/decision" {
				t.Fatalf("requests = %+v, want one POST decision", requests)
			}
			if requests[0].Authorization != "Bearer "+testAccess {
				t.Fatalf("Authorization = %q, want bearer token", requests[0].Authorization)
			}
			if requests[0].IdempotencyKey != "key-"+tc.verb {
				t.Fatalf("Idempotency-Key = %q, want key-%s", requests[0].IdempotencyKey, tc.verb)
			}
			body := decodeJSON[approvalDecisionRequestBody](t, requests[0].Body)
			if body.Decision != tc.decision {
				t.Fatalf("decision body = %+v, want {decision:%s}", body, tc.decision)
			}
			stdout := h.stdout.String()
			for _, want := range []string{"request-1", string(tc.decision), "accepted", "asynchronously"} {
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
		decision api.ApprovalDecision
	}{
		{"approve", api.ApprovalDecisionApproved},
		{"deny", api.ApprovalDecisionDenied},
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
			result := decodeJSON[approvalDecisionEvent](t, []byte(strings.TrimSpace(h.stdout.String())))
			if result.Event != "approval_decision_submitted" || result.ApprovalID != "request-1" || result.Decision != tc.decision || result.State != "accepted" {
				t.Fatalf("decision JSON = %+v", result)
			}
			if !strings.Contains(result.Next, "asynchronously") {
				t.Fatalf("next = %q, want async explanation", result.Next)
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
	requests := rec.snapshot()
	if requests[0].Path != "/api/v1/cli/approvals/approval#1/decision" || requests[0].EscapedPath != "/api/v1/cli/approvals/approval%231/decision" {
		t.Fatalf("path = %q escaped = %q, want escaped approval id", requests[0].Path, requests[0].EscapedPath)
	}
}

func TestApprovalDecisionSurfacesRefusals(t *testing.T) {
	cases := []struct {
		name       string
		verb       string
		status     int
		code       api.ErrorCode
		detail     string
		wantStderr []string
	}{
		{
			name:       "unknown approval",
			verb:       "approve",
			status:     http.StatusNotFound,
			code:       api.ErrorCodeApprovalNotFound,
			detail:     "The approval request was not found.",
			wantStderr: []string{"approval request request-1", "The approval request was not found."},
		},
		{
			name:       "not approver",
			verb:       "approve",
			status:     http.StatusForbidden,
			code:       api.ErrorCodeNotApprover,
			detail:     "You are not an approver for this approval request.",
			wantStderr: []string{"approval request request-1", "You are not an approver for this approval request."},
		},
		{
			name:       "self approval",
			verb:       "deny",
			status:     http.StatusForbidden,
			code:       api.ErrorCodeNotApprover,
			detail:     "You cannot decide your own access request.",
			wantStderr: []string{"approval request request-1", "You cannot decide your own access request."},
		},
		{
			name:       "already decided or expired",
			verb:       "deny",
			status:     http.StatusConflict,
			code:       api.ErrorCodeApprovalNotPending,
			detail:     "Only pending approval requests can be decided.",
			wantStderr: []string{"approval request request-1", "Only pending approval requests can be decided.", "decided", "expired"},
		},
		{
			name:       "idempotency conflict",
			verb:       "approve",
			status:     http.StatusConflict,
			code:       api.ErrorCodeIdempotencyConflict,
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
