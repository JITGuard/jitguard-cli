package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/testutil"
)

func TestShowRendersRequestAcrossLifecycle(t *testing.T) {
	requestedAt := testutil.MustTime("2026-12-01T09:00:00Z")
	approvalExpiry := testutil.MustTime("2026-12-01T17:00:00Z")
	startedAt := testutil.MustTime("2026-12-01T09:00:05Z")
	expiresAt := testutil.MustTime("2026-12-01T11:30:00Z")
	endedAt := testutil.MustTime("2026-12-01T10:30:00Z")
	tests := []struct {
		name    string
		detail  api.RequestDetail
		want    []string
		wantNot []string
	}{
		{
			name:   "checking",
			detail: testutil.DetailFrom(testutil.Summary("AR#life", "checking", requestedAt)),
			want:   []string{"checking", "waiting for evaluation"},
		},
		{
			name: "pending approval",
			detail: testutil.DetailFrom(
				pendingSummary("AR#life", requestedAt, ptrTime(approvalExpiry)),
				testutil.WithApprovalID("approval-1"),
			),
			want:    []string{"pending approval", "waiting on approval", "Approval: approval-1", "Approval expiry: 2026-12-01 17:00:00 UTC"},
			wantNot: []string{"2026-12-01 11:00:00 UTC"},
		},
		{
			name:   "approved awaiting grant",
			detail: testutil.DetailFrom(testutil.Summary("AR#life", "approved", requestedAt)),
			want:   []string{"approved", "awaiting grant"},
		},
		{
			name: "granted active promotion",
			detail: testutil.DetailFrom(
				testutil.Summary("AR#life", "granted", requestedAt, testutil.WithPromotion(
					testutil.Promotion("GRANT#life", "active", startedAt, testutil.WithPromotionExpiresAt(expiresAt)),
				)),
				testutil.WithPromotionID("GRANT#life"),
			),
			want: []string{"granted — Promotion active", "Promotion: GRANT#life", "Status: active", "Expires: 2026-12-01 11:30:00 UTC"},
		},
		{
			name: "ended completed promotion",
			detail: testutil.DetailFrom(
				testutil.Summary("AR#life", "granted", requestedAt, testutil.WithPromotion(
					testutil.Promotion(
						"GRANT#life",
						"completed",
						startedAt,
						testutil.WithPromotionExpiresAt(expiresAt),
						testutil.WithPromotionEndedAt(endedAt),
						testutil.WithPromotionEndReason("expired"),
					),
				)),
				testutil.WithPromotionID("GRANT#life"),
			),
			want: []string{"ended — Promotion completed", "Status: completed", "Ended: 2026-12-01 10:30:00 UTC", "Reason code: expired"},
		},
		{
			name: "ended cancelled promotion",
			detail: testutil.DetailFrom(
				testutil.Summary("AR#life", "granted", requestedAt, testutil.WithPromotion(
					testutil.Promotion(
						"GRANT#life",
						"cancelled",
						startedAt,
						testutil.WithPromotionEndedAt(testutil.MustTime("2026-12-01T09:20:00Z")),
						testutil.WithPromotionEndReason("cancelled"),
					),
				)),
				testutil.WithPromotionID("GRANT#life"),
			),
			want: []string{"ended — Promotion cancelled", "Status: cancelled", "Ended: 2026-12-01 09:20:00 UTC", "Reason code: cancelled"},
		},
		{
			name: "denied",
			detail: testutil.DetailFrom(
				testutil.Summary("AR#life", "denied", requestedAt, testutil.WithReasonCode("policy_denied")),
				testutil.WithResolvedAt(testutil.MustTime("2026-12-01T09:00:01Z")),
			),
			want: []string{"denied", "Outcome: denied", "Reason code: policy_denied", "Resolved: 2026-12-01 09:00:01 UTC"},
		},
		{
			name: "rejected",
			detail: testutil.DetailFrom(
				testutil.Summary("AR#life", "rejected", requestedAt, testutil.WithReasonCode("management_account_unsupported")),
			),
			want: []string{"rejected", "Outcome: rejected", "Reason code: management_account_unsupported"},
		},
		{
			name: "failed",
			detail: testutil.DetailFrom(
				testutil.Summary("AR#life", "failed", requestedAt, testutil.WithReasonCode("sso_error")),
			),
			want: []string{"failed", "Outcome: failed", "Reason code: sso_error"},
		},
		{
			name: "expired",
			detail: testutil.DetailFrom(
				testutil.Summary("AR#life", "expired", requestedAt, testutil.WithReasonCode("approval_expired")),
			),
			want: []string{"expired", "Outcome: expired", "Reason code: approval_expired"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := getRequestDetailHandler(t, "AR#life", "", func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, tt.detail, nil)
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
			for _, unwanted := range tt.wantNot {
				if strings.Contains(stdout, unwanted) {
					t.Fatalf("stdout = %q, must not contain %q", stdout, unwanted)
				}
			}
		})
	}
}

func TestShowPendingApprovalWithoutExpiryShowsPlaceholder(t *testing.T) {
	handler := getRequestDetailHandler(t, "AR#life", "", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, testutil.DetailFrom(
			pendingSummary("AR#life", testutil.MustTime("2026-12-01T09:00:00Z"), nil),
			testutil.WithApprovalID("approval-1"),
		), nil)
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("show", "AR#life", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "Approval expiry: unknown") {
		t.Fatalf("stdout = %q, want approval expiry placeholder", stdout)
	}
	if strings.Contains(stdout, "2026-12-01 11:00:00 UTC") {
		t.Fatalf("stdout = %q, must not derive approval expiry from durationSeconds", stdout)
	}
}

func TestShowJSONOutputMatchesContract(t *testing.T) {
	requestedAt := testutil.MustTime("2026-12-01T09:00:00Z")
	detail := testutil.DetailFrom(
		testutil.Summary("AR#life", "granted", requestedAt, testutil.WithPromotion(
			testutil.Promotion(
				"GRANT#life",
				"cancelled",
				testutil.MustTime("2026-12-01T09:00:05Z"),
				testutil.WithPromotionEndedAt(testutil.MustTime("2026-12-01T09:20:00Z")),
				testutil.WithPromotionEndReason("cancelled"),
			),
		)),
		testutil.WithRequesterDisplayName("Ada Lovelace"),
		testutil.WithPromotionID("GRANT#life"),
	)
	handler := getRequestDetailHandler(t, "AR#life", "", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, detail, nil)
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("show", "AR#life", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body api.RequestDetail
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q is not valid JSON: %v", h.stdout.String(), err)
	}
	if body.AccessRequestID != "AR#life" || body.DisplayState != "granted" || body.RequesterDisplayName != "Ada Lovelace" {
		t.Fatalf("json body = %+v", body)
	}
	if body.Promotion == nil || body.Promotion.Status != "cancelled" || body.Promotion.EndReason != "cancelled" {
		t.Fatalf("promotion json = %+v", body.Promotion)
	}
	if h.stdout.String() == "" || strings.Contains(h.stdout.String(), "Access request AR#life\n") {
		t.Fatalf("json stdout = %q, want only JSON", h.stdout.String())
	}
}

func TestShowPendingJSONIncludesApprovalExpiry(t *testing.T) {
	detail := testutil.DetailFrom(
		pendingSummary("AR#life", testutil.MustTime("2026-12-01T09:00:00Z"), ptrTime(testutil.MustTime("2026-12-01T17:00:00Z"))),
		testutil.WithApprovalID("approval-1"),
	)
	handler := getRequestDetailHandler(t, "AR#life", "", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, detail, nil)
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("show", "AR#life", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body api.RequestDetail
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q is not valid JSON: %v", h.stdout.String(), err)
	}
	if body.ApprovalExpiresAt == nil || !body.ApprovalExpiresAt.Equal(testutil.MustTime("2026-12-01T17:00:00Z")) {
		t.Fatalf("approvalExpiresAt = %v, want 17:00 UTC", body.ApprovalExpiresAt)
	}
}

func TestShowUnknownAndForeignIDsFailClearly(t *testing.T) {
	for _, id := range []string{"AR#unknown", "AR#someone-elses"} {
		t.Run(id, func(t *testing.T) {
			handler := getRequestDetailHandler(t, id, "", func(w http.ResponseWriter, r *http.Request) {
				writeProblem(w, http.StatusNotFound, "not_found", "Access request not found.")
			})
			h := newHarness(t, handler)
			h.authenticate()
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
		})
	}
}

func TestShowAPIErrorIsClear(t *testing.T) {
	handler := getRequestDetailHandler(t, "AR#evt-1", "", func(w http.ResponseWriter, r *http.Request) {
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
}

func TestShowRequiresExactlyOneID(t *testing.T) {
	tests := [][]string{
		{"show"},
		{"show", "AR#one", "extra"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := newHarness(t, noServerHandler(t))
			code := h.run(args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
			}
			if !strings.Contains(h.stderr.String(), "show requires exactly one access request id") {
				t.Fatalf("stderr = %q, want usage error", h.stderr.String())
			}
		})
	}
}

func TestShowRejectsMalformedFlagPrefix(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("show", "AR#life", "---json")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "bad flag syntax") {
		t.Fatalf("stderr = %q, want malformed flag error", h.stderr.String())
	}
}

func TestShowAcceptsSingleDashLongFlagsAfterPositional(t *testing.T) {
	detail := testutil.DetailFrom(testutil.Summary("AR#life", "checking", testutil.MustTime("2026-12-01T09:00:00Z")))
	handler := getRequestDetailHandler(t, "AR#life", "", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, detail, nil)
	})
	h := newHarness(t, handler)
	h.authenticate()
	code := h.run("show", "AR#life", "-endpoint", h.server.URL, "-json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	var body api.RequestDetail
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("stdout = %q is not valid JSON: %v", h.stdout.String(), err)
	}
	if body.AccessRequestID != "AR#life" {
		t.Fatalf("body = %+v", body)
	}
}
