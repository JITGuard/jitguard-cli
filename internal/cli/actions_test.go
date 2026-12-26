package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/cli"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

func seedSession(t *testing.T, h *harness) {
	t.Helper()
	endpoint := h.server.URL + "/api/v1/cli"
	err := h.store.Save(context.Background(), credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            testSessionID,
		AccessToken:          testAccess,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: fixedNow.Add(15 * time.Minute),
	})
	if err != nil {
		t.Fatalf("seed credentials: %v", err)
	}
}

func acceptedBody() api.ActionAcceptedResponse {
	return api.ActionAcceptedResponse{State: "accepted"}
}

type recordedRequest struct {
	Method         string
	Path           string
	EscapedPath    string
	Query          string
	IdempotencyKey string
	Authorization  string
	Body           []byte
	UserAgent      string
	VersionHeader  string
}

type actionRecorder struct {
	mu       sync.Mutex
	requests []recordedRequest
}

func readRequestBody(r *http.Request) []byte {
	if r.Body == nil {
		return nil
	}
	body, _ := io.ReadAll(r.Body)
	return body
}

func (r *actionRecorder) record(rq *http.Request) {
	body := readRequestBody(rq)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, recordedRequest{
		Method:         rq.Method,
		Path:           rq.URL.Path,
		EscapedPath:    rq.URL.EscapedPath(),
		Query:          rq.URL.RawQuery,
		IdempotencyKey: rq.Header.Get("Idempotency-Key"),
		Authorization:  rq.Header.Get("Authorization"),
		Body:           body,
		UserAgent:      rq.Header.Get("User-Agent"),
		VersionHeader:  rq.Header.Get("X-JitGuard-CLI-Version"),
	})
}

func (r *actionRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *actionRecorder) snapshot() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]recordedRequest, len(r.requests))
	for i, request := range r.requests {
		request.Body = append([]byte(nil), request.Body...)
		out[i] = request
	}
	return out
}

func decodeJSON[T any](t *testing.T, body []byte) T {
	t.Helper()
	var decoded T
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("could not decode JSON %q: %v", string(body), err)
	}
	return decoded
}

type extendRequestBody struct {
	ExtraDurationSeconds int `json:"extraDurationSeconds"`
}

type approvalDecisionRequestBody struct {
	Decision api.ApprovalDecision `json:"decision"`
}

type refreshTokenRequest struct {
	GrantType    string `json:"grantType"`
	RefreshToken string `json:"refreshToken"`
}

type extendEvent struct {
	Event                string `json:"event"`
	PromotionID          string `json:"promotionId"`
	ExtraDurationSeconds int    `json:"extraDurationSeconds"`
	State                string `json:"state"`
	Next                 string `json:"next"`
}

type endEvent struct {
	Event       string `json:"event"`
	PromotionID string `json:"promotionId"`
	State       string `json:"state"`
	Next        string `json:"next"`
}

func assertSameKeyAndBody(t *testing.T, requests []recordedRequest, wantKey, wantBody string) {
	t.Helper()
	if len(requests) == 0 {
		t.Fatal("no requests recorded")
	}
	if wantKey == "" {
		t.Fatal("wantKey must not be empty")
	}
	wantBodyBytes := []byte(wantBody)
	for i, request := range requests {
		if request.IdempotencyKey != wantKey {
			t.Fatalf("request %d Idempotency-Key = %q, want %q", i, request.IdempotencyKey, wantKey)
		}
		if string(request.Body) != string(wantBodyBytes) {
			t.Fatalf("request %d body = %q, want %q", i, request.Body, wantBody)
		}
	}
}

func activePromotionItem(promotionID, accountName, permissionSetName, expiresAt string) api.RequestSummary {
	return api.RequestSummary{
		AccessRequestID: "AR#" + promotionID,
		RequesterEmail:  "ada@example.com",
		PromotedEmail:   "ada@example.com",
		AccountPermissionSet: api.AccountPermissionSet{
			AccountID:         "267047063437",
			AccountName:       accountName,
			PermissionSetArn:  "arn:aws:sso:::permissionSet/ssoins-itest/ps-" + permissionSetName,
			PermissionSetName: permissionSetName,
		},
		RequestedAt:     "2026-12-01T09:00:00.000Z",
		DurationSeconds: 3600,
		Reason:          "incident",
		State:           "approved",
		DisplayState:    "granted",
		Promotion: &api.RequestPromotion{
			PromotionID: promotionID,
			Status:      "active",
			StartedAt:   "2026-12-01T09:00:05.000Z",
			ExpiresAt:   expiresAt,
		},
	}
}

func completedPromotionItem(promotionID string) api.RequestSummary {
	item := activePromotionItem(promotionID, "old-account", "ReadOnly", "2026-11-01T09:00:00.000Z")
	item.Promotion = &api.RequestPromotion{
		PromotionID: promotionID,
		Status:      "completed",
		StartedAt:   "2026-10-01T09:00:00.000Z",
		ExpiresAt:   "2026-10-01T10:00:00.000Z",
		EndedAt:     "2026-10-01T09:30:00.000Z",
	}
	return item
}

func requestsPage(items ...api.RequestSummary) api.RequestsPage {
	if items == nil {
		items = []api.RequestSummary{}
	}
	return api.RequestsPage{Items: items, NextCursor: nil}
}

func requestsPageWithCursor(cursor string, items ...api.RequestSummary) api.RequestsPage {
	if items == nil {
		items = []api.RequestSummary{}
	}
	return api.RequestsPage{Items: items, NextCursor: &cursor}
}

func closeConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		t.Error("response writer does not support hijacking")
		return
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		t.Errorf("Hijack() error = %v", err)
		return
	}
	_ = conn.Close()
}

func TestExtendExplicitPromotionAcceptsDurationSyntax(t *testing.T) {
	cases := []struct {
		input   string
		seconds int
	}{
		{"2", 7200},
		{"2h", 7200},
		{"90m", 5400},
		{"1.5", 5400},
		{"1.5h", 5400},
		{"45s", 45},
		{"1h30m", 5400},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			rec := &actionRecorder{}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.record(r)
				writeJSON(w, http.StatusAccepted, acceptedBody(), map[string]string{
					"X-JitGuard-CLI-Latest-Version":  testVersion,
					"X-JitGuard-CLI-Minimum-Version": testVersion,
				})
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			code := h.run("extend", "--endpoint", h.server.URL, "promo-1", tc.input)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			requests := rec.snapshot()
			if len(requests) != 1 || requests[0].Method != http.MethodPost {
				t.Fatalf("requests = %+v, want one POST", requests)
			}
			if requests[0].Path != "/api/v1/cli/promotions/promo-1/extend" || requests[0].EscapedPath != "/api/v1/cli/promotions/promo-1/extend" {
				t.Fatalf("path = %q escaped = %q, want extend endpoint", requests[0].Path, requests[0].EscapedPath)
			}
			if requests[0].Authorization != "Bearer "+testAccess {
				t.Fatalf("Authorization = %q, want Bearer access token", requests[0].Authorization)
			}
			if requests[0].IdempotencyKey == "" || len(requests[0].IdempotencyKey) > 256 {
				t.Fatalf("Idempotency-Key = %q, want 1-256 characters", requests[0].IdempotencyKey)
			}
			body := decodeJSON[extendRequestBody](t, requests[0].Body)
			if body.ExtraDurationSeconds != tc.seconds {
				t.Fatalf("request body = %+v, want %d seconds", body, tc.seconds)
			}
			stdout := h.stdout.String()
			for _, want := range []string{"promo-1", "accepted", "asynchronously"} {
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

func TestExtendJSONOutput(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("--endpoint", h.server.URL, "extend", "promo-1", "2h", "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	result := decodeJSON[extendEvent](t, []byte(strings.TrimSpace(h.stdout.String())))
	if result.Event != "promotion_extend_requested" {
		t.Fatalf("event = %q, want promotion_extend_requested", result.Event)
	}
	if result.PromotionID != "promo-1" || result.ExtraDurationSeconds != 7200 || result.State != "accepted" {
		t.Fatalf("extend JSON = %+v", result)
	}
	if !strings.Contains(result.Next, "asynchronously") {
		t.Fatalf("next = %q, want async explanation", result.Next)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestExtendSurfacesEngineAndValidationRefusals(t *testing.T) {
	cases := []struct {
		name                    string
		status                  int
		code                    api.ErrorCode
		detail                  string
		maxDurationSeconds      int
		maxExtraDurationSeconds int
		wantStderr              []string
	}{
		{
			name:       "not owner",
			status:     http.StatusForbidden,
			code:       api.ErrorCodeNotOwner,
			detail:     "You can only extend promotions you own.",
			wantStderr: []string{"cannot extend Promotion promo-1", "You can only extend promotions you own."},
		},
		{
			name:       "unknown or foreign id",
			status:     http.StatusNotFound,
			code:       api.ErrorCodePromotionNotFound,
			detail:     "The promotion was not found.",
			wantStderr: []string{"cannot extend Promotion promo-1", "The promotion was not found."},
		},
		{
			name:       "not active",
			status:     http.StatusConflict,
			code:       api.ErrorCodePromotionNotActive,
			detail:     "Only active promotions can be extended.",
			wantStderr: []string{"cannot extend Promotion promo-1", "Only active promotions can be extended."},
		},
		{
			name:                    "duration exceeded",
			status:                  http.StatusBadRequest,
			code:                    api.ErrorCodeDurationExceeded,
			detail:                  "The extension would exceed the 48-hour maximum promotion duration.",
			maxDurationSeconds:      172800,
			maxExtraDurationSeconds: 3600,
			wantStderr: []string{
				"cannot extend Promotion promo-1",
				"The extension would exceed the 48-hour maximum promotion duration.",
				"3600",
				"172800",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &actionRecorder{}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.record(r)
				problem := testProblem(tc.status, tc.code, tc.detail)
				problem.MaxDurationSeconds = tc.maxDurationSeconds
				problem.MaxExtraDurationSeconds = tc.maxExtraDurationSeconds
				writeProblemResponse(w, problem)
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			if rec.count() != 1 {
				t.Fatalf("server calls = %d, want 1 (non-retryable refusal)", rec.count())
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

func TestActionsRetryTransientFailuresWithSameKeyAndBody(t *testing.T) {
	cases := []struct {
		name          string
		args          []string
		key           string
		status        int
		code          api.ErrorCode
		detail        string
		retryAfter    string
		transportFail bool
		wantBody      string
		wantSleep     time.Duration
	}{
		{
			name:       "extend 503 publish_failed",
			args:       []string{"extend", "promo-1", "2h"},
			key:        "key-extend-503",
			status:     http.StatusServiceUnavailable,
			code:       api.ErrorCodePublishFailed,
			detail:     "The promotion extension could not be submitted. Retry the request with the same Idempotency-Key.",
			retryAfter: "2",
			wantBody:   `{"extraDurationSeconds":7200}`,
			wantSleep:  2 * time.Second,
		},
		{
			name:       "end 503 publish_failed",
			args:       []string{"end", "promo-1"},
			key:        "key-end-503",
			status:     http.StatusServiceUnavailable,
			code:       api.ErrorCodePublishFailed,
			detail:     "The promotion end request could not be submitted. Retry the request with the same Idempotency-Key.",
			retryAfter: "1",
			wantBody:   "",
			wantSleep:  time.Second,
		},
		{
			name:       "approve 503 publish_failed",
			args:       []string{"approve", "request-1"},
			key:        "key-approve-503",
			status:     http.StatusServiceUnavailable,
			code:       api.ErrorCodePublishFailed,
			detail:     "The approval decision could not be submitted. Retry the request with the same Idempotency-Key.",
			retryAfter: "2",
			wantBody:   `{"decision":"approved"}`,
			wantSleep:  2 * time.Second,
		},
		{
			name:      "end 503 without Retry-After uses backoff",
			args:      []string{"end", "promo-1"},
			key:       "key-end-503-backoff",
			status:    http.StatusServiceUnavailable,
			code:      api.ErrorCodePublishFailed,
			detail:    "The promotion end request could not be submitted. Retry the request with the same Idempotency-Key.",
			wantBody:  "",
			wantSleep: time.Second,
		},
		{
			name:       "extend 409 idempotency_in_progress",
			args:       []string{"extend", "promo-1", "2h"},
			key:        "key-extend-409",
			status:     http.StatusConflict,
			code:       api.ErrorCodeIdempotencyInProgress,
			detail:     "A request with this Idempotency-Key is still in progress. Retry shortly.",
			retryAfter: "1",
			wantBody:   `{"extraDurationSeconds":7200}`,
			wantSleep:  time.Second,
		},
		{
			name:          "extend transport failure",
			args:          []string{"extend", "promo-1", "2h"},
			key:           "key-extend-transport",
			transportFail: true,
			wantBody:      `{"extraDurationSeconds":7200}`,
			wantSleep:     time.Second,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
					if tc.transportFail {
						closeConnection(t, w)
						return
					}
					if tc.retryAfter != "" {
						w.Header().Set("Retry-After", tc.retryAfter)
					}
					writeProblem(w, tc.status, tc.code, tc.detail)
					return
				}
				writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
			})
			h := newHarness(t, handler)
			h.keys.set(tc.key)
			seedSession(t, h)
			args := append(append([]string{}, tc.args...), "--endpoint", h.server.URL)
			code := h.run(args...)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
			}
			requests := rec.snapshot()
			if len(requests) != 2 {
				t.Fatalf("server calls = %d, want 2", len(requests))
			}
			assertSameKeyAndBody(t, requests, tc.key, tc.wantBody)
			sleeps := h.sleeper.durations()
			if len(sleeps) != 1 || sleeps[0] != tc.wantSleep {
				t.Fatalf("sleeps = %v, want [%v]", sleeps, tc.wantSleep)
			}
		})
	}
}

func TestActionsBoundPersistent503Retries(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		key    string
		body   string
		detail string
	}{
		{
			name:   "extend",
			args:   []string{"extend", "promo-1", "2h"},
			key:    "key-extend-bounded",
			body:   `{"extraDurationSeconds":7200}`,
			detail: "The promotion extension could not be submitted. Retry the request with the same Idempotency-Key.",
		},
		{
			name:   "end",
			args:   []string{"end", "promo-1"},
			key:    "key-end-bounded",
			body:   "",
			detail: "The promotion end request could not be submitted. Retry the request with the same Idempotency-Key.",
		},
		{
			name:   "approve",
			args:   []string{"approve", "request-1"},
			key:    "key-approve-bounded",
			body:   `{"decision":"approved"}`,
			detail: "The approval decision could not be submitted. Retry the request with the same Idempotency-Key.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &actionRecorder{}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.record(r)
				w.Header().Set("Retry-After", "1")
				writeProblem(w, http.StatusServiceUnavailable, api.ErrorCodePublishFailed, tc.detail)
			})
			h := newHarness(t, handler)
			h.keys.set(tc.key)
			seedSession(t, h)
			args := append(append([]string{}, tc.args...), "--endpoint", h.server.URL)
			code := h.run(args...)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
			}
			requests := rec.snapshot()
			if len(requests) != 4 {
				t.Fatalf("server calls = %d, want 4 bounded attempts", len(requests))
			}
			assertSameKeyAndBody(t, requests, tc.key, tc.body)
			sleeps := h.sleeper.durations()
			if len(sleeps) != 3 {
				t.Fatalf("sleeps = %v, want 3 bounded backoffs", sleeps)
			}
			for i, sleep := range sleeps {
				if sleep != time.Second {
					t.Fatalf("sleeps[%d] = %v, want 1s from Retry-After", i, sleep)
				}
			}
			stderr := h.stderr.String()
			if !strings.Contains(stderr, tc.detail) || !strings.Contains(stderr, "4 attempts") {
				t.Fatalf("stderr = %q, want bounded failure detail", stderr)
			}
		})
	}
}

func TestActionsDoNotRetryIdempotencyConflict(t *testing.T) {
	cases := []struct {
		name string
		args []string
		key  string
	}{
		{"extend", []string{"extend", "promo-1", "2h"}, "key-extend-conflict"},
		{"end", []string{"end", "promo-1"}, "key-end-conflict"},
		{"approve", []string{"approve", "request-1"}, "key-approve-conflict"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &actionRecorder{}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.record(r)
				writeProblem(w, http.StatusConflict, api.ErrorCodeIdempotencyConflict, "This Idempotency-Key was already used with a different request body.")
			})
			h := newHarness(t, handler)
			h.keys.set(tc.key)
			seedSession(t, h)
			args := append(append([]string{}, tc.args...), "--endpoint", h.server.URL)
			code := h.run(args...)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
			}
			if rec.count() != 1 {
				t.Fatalf("server calls = %d, want 1 (no retry on conflict)", rec.count())
			}
			if len(h.sleeper.durations()) != 0 {
				t.Fatalf("sleeps = %v, want none", h.sleeper.durations())
			}
			stderr := strings.ToLower(h.stderr.String())
			if !strings.Contains(stderr, "conflict") || !strings.Contains(stderr, "idempotency") {
				t.Fatalf("stderr = %q, want clear idempotency conflict error", h.stderr.String())
			}
		})
	}
}

func TestExtendUsesFreshIdempotencyKeyPerAction(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	h.keys.set("key-action-1", "key-action-2")
	seedSession(t, h)
	for range 2 {
		if code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h"); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
	}
	requests := rec.snapshot()
	if len(requests) != 2 || requests[0].IdempotencyKey != "key-action-1" || requests[1].IdempotencyKey != "key-action-2" {
		t.Fatalf("requests = %+v, want injected distinct keys per action", requests)
	}
}

func TestExtendFailsBeforeAPICallWhenKeyGenerationFails(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server must not be called when key generation fails: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})
	h := newHarness(t, handler)
	h.keys.fail(errors.New("entropy source unavailable"))
	seedSession(t, h)
	code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "entropy source unavailable") {
		t.Fatalf("stderr = %q, want key generation failure", h.stderr.String())
	}
}

func TestExtendNotLoggedInDoesNotCallAPI(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server must not be called without stored credentials: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})
	h := newHarness(t, handler)
	code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "jitguard login") {
		t.Fatalf("stderr = %q, want login instruction", h.stderr.String())
	}
}

func TestExtendRejectsInvalidDurationsAndArguments(t *testing.T) {
	cases := [][]string{
		{"extend", "promo-1", "abc"},
		{"extend", "promo-1", "0"},
		{"extend", "promo-1", "1.5s"},
		{"extend", "promo-1", "-1h"},
		{"extend", "promo-1", "2h", "extra"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("server must not be called on invalid input: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			code := h.run(append(append([]string{}, args...), "--endpoint", h.server.URL)...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			if !strings.Contains(h.stderr.String(), "Error:") {
				t.Fatalf("stderr = %q, want usage error", h.stderr.String())
			}
		})
	}
}

func TestEndExplicitPromotion(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("end", "--endpoint", h.server.URL, "GRANT#42")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 1 || requests[0].Method != http.MethodPost {
		t.Fatalf("requests = %+v, want one POST", requests)
	}
	if requests[0].Path != "/api/v1/cli/promotions/GRANT#42/end" || requests[0].EscapedPath != "/api/v1/cli/promotions/GRANT%2342/end" {
		t.Fatalf("path = %q escaped = %q, want escaped end endpoint", requests[0].Path, requests[0].EscapedPath)
	}
	if requests[0].Authorization != "Bearer "+testAccess {
		t.Fatalf("Authorization = %q, want bearer token", requests[0].Authorization)
	}
	if requests[0].IdempotencyKey == "" || len(requests[0].IdempotencyKey) > 256 {
		t.Fatalf("Idempotency-Key = %q, want 1-256 characters", requests[0].IdempotencyKey)
	}
	if len(requests[0].Body) != 0 {
		t.Fatalf("end request body = %q, want empty", requests[0].Body)
	}
	stdout := h.stdout.String()
	for _, want := range []string{"GRANT#42", "accepted", "asynchronously"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestEndJSONOutput(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("end", "--json", "--endpoint", h.server.URL, "promo-1")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	result := decodeJSON[endEvent](t, []byte(strings.TrimSpace(h.stdout.String())))
	if result.Event != "promotion_end_requested" || result.PromotionID != "promo-1" || result.State != "accepted" {
		t.Fatalf("end JSON = %+v", result)
	}
	if !strings.Contains(result.Next, "asynchronously") {
		t.Fatalf("next = %q, want async explanation", result.Next)
	}
}

func TestEndSurfacesEngineRefusals(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   api.ErrorCode
		detail string
	}{
		{"not owner", http.StatusForbidden, api.ErrorCodeNotOwner, "You can only end promotions you own."},
		{"unknown or foreign id", http.StatusNotFound, api.ErrorCodePromotionNotFound, "The promotion was not found."},
		{"not active", http.StatusConflict, api.ErrorCodePromotionNotActive, "Only active promotions can be ended."},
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
			code := h.run("end", "--endpoint", h.server.URL, "promo-1")
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
			}
			if rec.count() != 1 {
				t.Fatalf("server calls = %d, want 1", rec.count())
			}
			stderr := h.stderr.String()
			if !strings.Contains(stderr, "cannot end Promotion promo-1") || !strings.Contains(stderr, tc.detail) {
				t.Fatalf("stderr = %q, want clear refusal with %q", stderr, tc.detail)
			}
		})
	}
}

func TestExtendPickerSelectsActivePromotionAndPromptsDuration(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			writeJSON(w, http.StatusOK, requestsPage(
				activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
				completedPromotionItem("promo-9"),
				activePromotionItem("promo-2", "prod", "ReadOnly", "2026-12-01T12:00:00.000Z"),
			), nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-2/extend":
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.keys.set("key-picker-extend")
	h.deps.Stdin = strings.NewReader("2\n30m\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost {
		t.Fatalf("requests = %+v, want GET then POST", requests)
	}
	if requests[0].Path != "/api/v1/cli/requests" || requests[1].Path != "/api/v1/cli/promotions/promo-2/extend" {
		t.Fatalf("paths = %q, %q", requests[0].Path, requests[1].Path)
	}
	query, err := url.ParseQuery(requests[0].Query)
	if err != nil {
		t.Fatalf("parse query %q: %v", requests[0].Query, err)
	}
	if query.Get("status") != "active" {
		t.Fatalf("requests query = %q, want status=active", requests[0].Query)
	}
	body := decodeJSON[extendRequestBody](t, requests[1].Body)
	if body.ExtraDurationSeconds != 1800 {
		t.Fatalf("extend body = %+v, want 1800 seconds", body)
	}
	stdout := h.stdout.String()
	for _, want := range []string{"promo-1", "promo-2", "Extension requested for Promotion promo-2", "+30m"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "promo-9") {
		t.Fatalf("stdout = %q, must not offer completed Promotion promo-9", stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestEndPickerSelectsActivePromotion(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			writeJSON(w, http.StatusOK, requestsPage(
				activePromotionItem("promo-3", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
			), nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-3/end":
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("1\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("end", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost {
		t.Fatalf("requests = %+v, want GET then POST", requests)
	}
	if requests[1].Path != "/api/v1/cli/promotions/promo-3/end" || len(requests[1].Body) != 0 {
		t.Fatalf("end request = %+v, want promo-3 end with empty body", requests[1])
	}
	if !strings.Contains(h.stdout.String(), "End requested for Promotion promo-3") {
		t.Fatalf("stdout = %q, want end accepted result", h.stdout.String())
	}
}

func TestExtendDurationOnlyPicksPromotionInteractively(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			writeJSON(w, http.StatusOK, requestsPage(
				activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
			), nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-1/extend":
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("1\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--endpoint", h.server.URL, "45m")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 2 {
		t.Fatalf("requests = %+v, want GET then POST", requests)
	}
	if body := decodeJSON[extendRequestBody](t, requests[1].Body); body.ExtraDurationSeconds != 2700 {
		t.Fatalf("body = %+v, want extend by 2700 seconds", body)
	}
}

func TestExtendExplicitPromotionPromptsForDuration(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-1/extend" {
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
			return
		}
		http.NotFound(w, r)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("30m\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--endpoint", h.server.URL, "promo-1")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 1 || requests[0].Path != "/api/v1/cli/promotions/promo-1/extend" {
		t.Fatalf("requests = %+v, want only extend (no requests picker)", requests)
	}
	if body := decodeJSON[extendRequestBody](t, requests[0].Body); body.ExtraDurationSeconds != 1800 {
		t.Fatalf("extend body = %+v, want 1800 seconds", body)
	}
}

func TestInteractivePickerPaginatesActivePromotions(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			if r.URL.Query().Get("cursor") == "cursor-1" {
				writeJSON(w, http.StatusOK, requestsPage(
					activePromotionItem("promo-2", "prod", "ReadOnly", "2026-12-01T12:00:00.000Z"),
				), nil)
				return
			}
			writeJSON(w, http.StatusOK, requestsPageWithCursor("cursor-1",
				activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
			), nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-2/extend":
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("2\n1h\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 3 || requests[2].Path != "/api/v1/cli/promotions/promo-2/extend" {
		t.Fatalf("requests = %+v, want two GET pages then POST", requests)
	}
	if body := decodeJSON[extendRequestBody](t, requests[2].Body); body.ExtraDurationSeconds != 3600 {
		t.Fatalf("extend body = %+v, want 3600 seconds", body)
	}
	first, _ := url.ParseQuery(requests[0].Query)
	second, _ := url.ParseQuery(requests[1].Query)
	if first.Get("status") != "active" || first.Get("cursor") != "" || second.Get("cursor") != "cursor-1" {
		t.Fatalf("queries = %q then %q, want active page then cursor page", requests[0].Query, requests[1].Query)
	}
}

func TestPickerEmptyActivePromotionsFailsClearly(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"extend", []string{"extend"}, "no active Promotions to extend"},
		{"end", []string{"end"}, "no active Promotions to end"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &actionRecorder{}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.record(r)
				if r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests" {
					writeJSON(w, http.StatusOK, requestsPage(), nil)
					return
				}
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			h.deps.Stdin = strings.NewReader("1\n")
			h.deps.IsTTY = func(io.Reader) bool { return true }
			args := append(append([]string{}, tc.args...), "--endpoint", h.server.URL)
			code := h.run(args...)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			if rec.count() != 1 {
				t.Fatalf("server calls = %d, want only the active list GET", rec.count())
			}
			if !strings.Contains(h.stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want %q", h.stderr.String(), tc.want)
			}
		})
	}
}

func TestPickerRepromptsOnInvalidSelection(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			writeJSON(w, http.StatusOK, requestsPage(
				activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
				activePromotionItem("promo-2", "prod", "ReadOnly", "2026-12-01T12:00:00.000Z"),
			), nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-2/extend":
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("nope\n2\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--endpoint", h.server.URL, "2h")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 2 || requests[1].Path != "/api/v1/cli/promotions/promo-2/extend" {
		t.Fatalf("requests = %+v, want promo-2 extend", requests)
	}
	if body := decodeJSON[extendRequestBody](t, requests[1].Body); body.ExtraDurationSeconds != 7200 {
		t.Fatalf("extend body = %+v, want 7200 seconds", body)
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "between 1 and 2") {
		t.Fatalf("stdout = %q, want picker reprompt feedback", stdout)
	}
	if strings.Contains(stdout, "invalid duration") {
		t.Fatalf("stdout = %q, must not contain duration prompt feedback", stdout)
	}
}

func TestExtendDurationPromptRepromptsOnInvalidInput(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-1/extend" {
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
			return
		}
		http.NotFound(w, r)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("bogus\n1h\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--endpoint", h.server.URL, "promo-1")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 1 || requests[0].Path != "/api/v1/cli/promotions/promo-1/extend" {
		t.Fatalf("requests = %+v, want only promo-1 extend", requests)
	}
	if body := decodeJSON[extendRequestBody](t, requests[0].Body); body.ExtraDurationSeconds != 3600 {
		t.Fatalf("extend body = %+v, want 3600 seconds", body)
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "invalid duration") {
		t.Fatalf("stdout = %q, want duration reprompt feedback", stdout)
	}
	if strings.Contains(stdout, "between 1 and 2") {
		t.Fatalf("stdout = %q, must not contain picker feedback", stdout)
	}
}

func TestJSONModeInteractivePromptsStayOffStdout(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			writeJSON(w, http.StatusOK, requestsPage(
				activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
			), nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-1/extend":
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("1\n1h\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--json", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	result := decodeJSON[extendEvent](t, []byte(strings.TrimSpace(h.stdout.String())))
	if result.Event != "promotion_extend_requested" || result.PromotionID != "promo-1" {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(h.stderr.String(), "promo-1") || !strings.Contains(h.stderr.String(), "duration") {
		t.Fatalf("stderr = %q, want interactive prompts on stderr in JSON mode", h.stderr.String())
	}
}

func TestNonTTYRequiresExplicitArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"extend no args", []string{"extend"}, []string{"not a terminal", "promotionId", "duration"}},
		{"extend id without duration", []string{"extend", "promo-1"}, []string{"not a terminal", "duration"}},
		{"extend duration without id", []string{"extend", "2h"}, []string{"not a terminal", "promotionId"}},
		{"end no args", []string{"end"}, []string{"not a terminal", "promotionId"}},
		{"end extra args", []string{"end", "promo-1", "extra"}, []string{"at most a promotionId"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("server must not be called on usage error: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			})
			h := newHarness(t, handler)
			seedSession(t, h)
			h.deps.Stdin = strings.NewReader("")
			h.deps.IsTTY = func(io.Reader) bool { return false }
			args := append(append([]string{}, tc.args...), "--endpoint", h.server.URL)
			code := h.run(args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			stderr := h.stderr.String()
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
				}
			}
		})
	}
}

func TestExtendRefreshesExpiredTokenWithSameIdempotencyKeyAndBody(t *testing.T) {
	const rotatedAccess = "jgi_cli_at_rotated_access"
	const rotatedRefresh = "jgi_cli_rt_rotated_refresh"
	rec := &actionRecorder{}
	var mu sync.Mutex
	tokenCalls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/auth/token":
			body := decodeJSON[refreshTokenRequest](t, readRequestBody(r))
			if body.GrantType != "refresh_token" || body.RefreshToken != testRefresh {
				t.Errorf("refresh body = %+v, want refresh_token grant", body)
			}
			mu.Lock()
			tokenCalls++
			mu.Unlock()
			writeJSON(w, http.StatusOK, api.TokenResponse{
				AccessToken:          rotatedAccess,
				RefreshToken:         rotatedRefresh,
				TokenType:            "Bearer",
				AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC),
				ExpiresInSeconds:     900,
				SessionID:            testSessionID,
			}, nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-1/extend":
			rec.record(r)
			if r.Header.Get("Authorization") != "Bearer "+rotatedAccess {
				writeProblem(w, http.StatusUnauthorized, "unauthorized", "token expired")
				return
			}
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	h.keys.set("key-refresh")
	seedSession(t, h)
	code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 2 {
		t.Fatalf("server calls = %d, want 2", len(requests))
	}
	assertSameKeyAndBody(t, requests, "key-refresh", `{"extraDurationSeconds":7200}`)
	if requests[0].Authorization != "Bearer "+testAccess || requests[1].Authorization != "Bearer "+rotatedAccess {
		t.Fatalf("Authorization headers = %q and %q, want old token then refreshed token", requests[0].Authorization, requests[1].Authorization)
	}
	mu.Lock()
	refreshes := tokenCalls
	mu.Unlock()
	if refreshes != 1 {
		t.Fatalf("refresh calls = %d, want 1", refreshes)
	}
	stored, err := h.store.Load(context.Background(), h.server.URL+"/api/v1/cli")
	if err != nil {
		t.Fatalf("load rotated credentials: %v", err)
	}
	if stored.AccessToken != rotatedAccess || stored.RefreshToken != rotatedRefresh {
		t.Fatalf("stored credentials = %+v, want rotated tokens", stored)
	}
}

func TestExtendRetriesClientTimeoutWithSameKeyAndBody(t *testing.T) {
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
			<-r.Context().Done()
			return
		}
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	h.deps.HTTPClient = &http.Client{Timeout: 50 * time.Millisecond}
	h.keys.set("key-timeout")
	seedSession(t, h)
	code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	requests := rec.snapshot()
	if len(requests) != 2 {
		t.Fatalf("server calls = %d, want 2 after client timeout", len(requests))
	}
	assertSameKeyAndBody(t, requests, "key-timeout", `{"extraDurationSeconds":7200}`)
	sleeps := h.sleeper.durations()
	if len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("sleeps = %v, want one 1s backoff", sleeps)
	}
}

func TestExtendCallerDeadlineIsNotRetried(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		t.Errorf("server must not be called with an expired caller deadline")
		http.NotFound(w, r)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdout = &h.stdout
	h.deps.Stderr = &h.stderr
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	code := cli.New(h.deps).Run(ctx, []string{"extend", "--endpoint", h.server.URL, "promo-1", "2h"})
	if code != 130 {
		t.Fatalf("exit code = %d, want 130; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	if rec.count() != 0 {
		t.Fatalf("server calls = %d, want 0", rec.count())
	}
	if sleeps := h.sleeper.durations(); len(sleeps) != 0 {
		t.Fatalf("sleeps = %v, want none", sleeps)
	}
}

func TestExtendVersionUnsupportedExitsUpgradeRequiredWithoutRetry(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.Header().Set("X-JitGuard-CLI-Latest-Version", "1.2.0")
		w.Header().Set("X-JitGuard-CLI-Minimum-Version", "1.0.0")
		writeProblemResponse(w, api.Problem{
			Type:      "https://api.jitguard.com/problems/upgrade-required",
			Title:     "Upgrade Required",
			Status:    http.StatusUpgradeRequired,
			Detail:    "JITGuard CLI 0.1.0 is below the minimum supported version 1.0.0. Upgrade the CLI to continue.",
			Error:     api.ErrorCodeCLIVersionUnsupported,
			RequestID: "req-upgrade",
		})
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
	if code != 4 {
		t.Fatalf("exit code = %d, want 4; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	if rec.count() != 1 {
		t.Fatalf("server calls = %d, want 1 (no retry on 426)", rec.count())
	}
	stderr := h.stderr.String()
	for _, want := range []string{"minimum supported version 1.0.0", "Upgrade"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on 426", h.stdout.String())
	}
	if len(h.sleeper.durations()) != 0 {
		t.Fatalf("sleeps = %v, want none", h.sleeper.durations())
	}
}

func TestExtendVersionWarningStaysOnStderrInJSONMode(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusAccepted, acceptedBody(), map[string]string{
			"X-JitGuard-CLI-Latest-Version":  "0.2.0",
			"X-JitGuard-CLI-Minimum-Version": testVersion,
		})
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("extend", "--json", "--endpoint", h.server.URL, "promo-1", "2h")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	result := decodeJSON[extendEvent](t, []byte(strings.TrimSpace(h.stdout.String())))
	if result.Event != "promotion_extend_requested" {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(h.stderr.String(), "newer JITGuard CLI") || !strings.Contains(h.stderr.String(), "0.2.0") {
		t.Fatalf("stderr = %q, want newer version warning", h.stderr.String())
	}
}

func TestExtendRetryInterruptedExitsInterrupted(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.Header().Set("Retry-After", "5")
		writeProblem(w, http.StatusServiceUnavailable, api.ErrorCodePublishFailed, "The promotion extension could not be submitted. Retry the request with the same Idempotency-Key.")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHarness(t, handler)
	h.keys.set("key-interrupted")
	seedSession(t, h)
	h.sleeper.onWait = func(context.Context, time.Duration) error {
		cancel()
		return context.Canceled
	}
	h.deps.Stdout = &h.stdout
	h.deps.Stderr = &h.stderr
	code := cli.New(h.deps).Run(ctx, []string{"extend", "--endpoint", h.server.URL, "promo-1", "2h"})
	if code != 130 {
		t.Fatalf("exit code = %d, want 130; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	if rec.count() != 1 {
		t.Fatalf("server calls = %d, want 1 before interruption", rec.count())
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on interruption", h.stdout.String())
	}
}
