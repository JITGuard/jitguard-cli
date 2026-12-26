package cli_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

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

func acceptedBody() map[string]any {
	return map[string]any{"state": "accepted"}
}

type actionRecorder struct {
	mu          sync.Mutex
	methods     []string
	paths       []string
	escaped     []string
	keys        []string
	auths       []string
	bodies      [][]byte
	userAgents  []string
	versionHdrs []string
	queries     []string
}

func (r *actionRecorder) record(rq *http.Request) []byte {
	var body []byte
	if rq.Body != nil {
		buf := make([]byte, 0, 256)
		tmp := make([]byte, 256)
		for {
			n, err := rq.Body.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
			}
			if err != nil {
				break
			}
		}
		body = buf
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.methods = append(r.methods, rq.Method)
	r.paths = append(r.paths, rq.URL.Path)
	r.escaped = append(r.escaped, rq.URL.EscapedPath())
	r.keys = append(r.keys, rq.Header.Get("Idempotency-Key"))
	r.auths = append(r.auths, rq.Header.Get("Authorization"))
	r.bodies = append(r.bodies, body)
	r.userAgents = append(r.userAgents, rq.Header.Get("User-Agent"))
	r.versionHdrs = append(r.versionHdrs, rq.Header.Get("X-JitGuard-CLI-Version"))
	r.queries = append(r.queries, rq.URL.RawQuery)
	return body
}

func (r *actionRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.methods)
}

func (r *actionRecorder) snapshot() (methods, paths, escaped, keys, auths []string, bodies [][]byte, queries []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	copySlice := func(in []string) []string { return append([]string(nil), in...) }
	copyBodies := func(in [][]byte) [][]byte {
		out := make([][]byte, len(in))
		for i := range in {
			out[i] = append([]byte(nil), in[i]...)
		}
		return out
	}
	return copySlice(r.methods), copySlice(r.paths), copySlice(r.escaped), copySlice(r.keys), copySlice(r.auths), copyBodies(r.bodies), copySlice(r.queries)
}

func decodeJSONBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("request body %q is not JSON: %v", string(body), err)
	}
	return decoded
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
			methods, paths, escaped, keys, auths, bodies, _ := rec.snapshot()
			if len(methods) != 1 || methods[0] != http.MethodPost {
				t.Fatalf("methods = %v, want one POST", methods)
			}
			if paths[0] != "/api/v1/cli/promotions/promo-1/extend" || escaped[0] != "/api/v1/cli/promotions/promo-1/extend" {
				t.Fatalf("path = %q escaped = %q, want extend endpoint", paths[0], escaped[0])
			}
			if auths[0] != "Bearer "+testAccess {
				t.Fatalf("Authorization = %q, want Bearer access token", auths[0])
			}
			if keys[0] == "" || len(keys[0]) > 256 {
				t.Fatalf("Idempotency-Key = %q, want 1-256 characters", keys[0])
			}
			body := decodeJSONBody(t, bodies[0])
			if len(body) != 1 || body["extraDurationSeconds"] != float64(tc.seconds) {
				t.Fatalf("request body = %v, want {extraDurationSeconds: %d}", body, tc.seconds)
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
	var result map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(h.stdout.String())), &result); err != nil {
		t.Fatalf("stdout = %q, want JSON object: %v", h.stdout.String(), err)
	}
	if result["event"] != "promotion_extend_requested" {
		t.Fatalf("event = %v, want promotion_extend_requested", result["event"])
	}
	if result["promotionId"] != "promo-1" || result["extraDurationSeconds"] != float64(7200) || result["state"] != "accepted" {
		t.Fatalf("extend JSON = %v", result)
	}
	if next, _ := result["next"].(string); !strings.Contains(next, "asynchronously") {
		t.Fatalf("next = %q, want async explanation", next)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func writeProblemWithExtras(w http.ResponseWriter, status int, code, detail string, extras map[string]any) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	body := map[string]any{
		"type":      "https://api.jitguard.com/problems/test",
		"title":     http.StatusText(status),
		"status":    status,
		"detail":    detail,
		"error":     code,
		"requestId": "req-test",
	}
	for k, v := range extras {
		body[k] = v
	}
	_ = json.NewEncoder(w).Encode(body)
}

func TestExtendSurfacesEngineAndValidationRefusals(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		code       string
		detail     string
		extras     map[string]any
		wantStderr []string
	}{
		{
			name:       "not owner",
			status:     http.StatusForbidden,
			code:       "not_owner",
			detail:     "You can only extend promotions you own.",
			wantStderr: []string{"cannot extend Promotion promo-1", "You can only extend promotions you own."},
		},
		{
			name:       "unknown or foreign id",
			status:     http.StatusNotFound,
			code:       "promotion_not_found",
			detail:     "The promotion was not found.",
			wantStderr: []string{"cannot extend Promotion promo-1", "The promotion was not found."},
		},
		{
			name:       "not active",
			status:     http.StatusConflict,
			code:       "promotion_not_active",
			detail:     "Only active promotions can be extended.",
			wantStderr: []string{"cannot extend Promotion promo-1", "Only active promotions can be extended."},
		},
		{
			name:   "duration exceeded",
			status: http.StatusBadRequest,
			code:   "duration_exceeded",
			detail: "The extension would exceed the 48-hour maximum promotion duration.",
			extras: map[string]any{
				"maxDurationSeconds":      172800,
				"maxExtraDurationSeconds": 3600,
			},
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
				writeProblemWithExtras(w, tc.status, tc.code, tc.detail, tc.extras)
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

func TestExtendRetriesTransientFailuresWithSameKeyAndBody(t *testing.T) {
	t.Run("503 publish_failed then accepted", func(t *testing.T) {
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
				writeProblem(w, http.StatusServiceUnavailable, "publish_failed", "The promotion extension could not be submitted. Retry the request with the same Idempotency-Key.")
				return
			}
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		})
		h := newHarness(t, handler)
		seedSession(t, h)
		code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		_, _, _, keys, _, bodies, _ := rec.snapshot()
		if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
			t.Fatalf("Idempotency-Keys = %v, want same non-empty key on retry", keys)
		}
		if len(bodies) != 2 || string(bodies[0]) != string(bodies[1]) {
			t.Fatalf("bodies = %q, want identical bytes on retry", bodies)
		}
		if sleeps := h.sleeper.durations(); len(sleeps) != 1 || sleeps[0] != 2*time.Second {
			t.Fatalf("sleeps = %v, want [2s] from Retry-After", sleeps)
		}
	})

	t.Run("409 idempotency_in_progress then accepted", func(t *testing.T) {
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
				w.Header().Set("Retry-After", "1")
				writeProblem(w, http.StatusConflict, "idempotency_in_progress", "A request with this Idempotency-Key is still in progress. Retry shortly.")
				return
			}
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		})
		h := newHarness(t, handler)
		seedSession(t, h)
		code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		_, _, _, keys, _, bodies, _ := rec.snapshot()
		if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
			t.Fatalf("Idempotency-Keys = %v, want same non-empty key on retry", keys)
		}
		if len(bodies) != 2 || string(bodies[0]) != string(bodies[1]) {
			t.Fatalf("bodies = %q, want identical bytes on retry", bodies)
		}
		if sleeps := h.sleeper.durations(); len(sleeps) != 1 || sleeps[0] != time.Second {
			t.Fatalf("sleeps = %v, want [1s] from Retry-After", sleeps)
		}
	})

	t.Run("transport failure then accepted", func(t *testing.T) {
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
				return
			}
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		})
		h := newHarness(t, handler)
		seedSession(t, h)
		code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		_, _, _, keys, _, bodies, _ := rec.snapshot()
		if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
			t.Fatalf("Idempotency-Keys = %v, want same non-empty key on retry", keys)
		}
		if len(bodies) != 2 || string(bodies[0]) != string(bodies[1]) {
			t.Fatalf("bodies = %q, want identical bytes on retry", bodies)
		}
		if sleeps := h.sleeper.durations(); len(sleeps) != 1 || sleeps[0] <= 0 {
			t.Fatalf("sleeps = %v, want one positive backoff", sleeps)
		}
	})

	t.Run("persistent 503 is bounded", func(t *testing.T) {
		rec := &actionRecorder{}
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec.record(r)
			w.Header().Set("Retry-After", "1")
			writeProblem(w, http.StatusServiceUnavailable, "publish_failed", "The promotion extension could not be submitted. Retry the request with the same Idempotency-Key.")
		})
		h := newHarness(t, handler)
		seedSession(t, h)
		code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		if rec.count() != 4 {
			t.Fatalf("server calls = %d, want 4 bounded attempts", rec.count())
		}
		_, _, _, keys, _, bodies, _ := rec.snapshot()
		for i := range keys {
			if keys[i] == "" || keys[i] != keys[0] {
				t.Fatalf("Idempotency-Keys = %v, want same key on every attempt", keys)
			}
			if string(bodies[i]) != string(bodies[0]) {
				t.Fatalf("bodies[%d] = %q, want identical bytes", i, bodies[i])
			}
		}
		if sleeps := h.sleeper.durations(); len(sleeps) != 3 {
			t.Fatalf("sleeps = %v, want 3 bounded backoffs", sleeps)
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "The promotion extension could not be submitted.") || !strings.Contains(stderr, "4 attempts") {
			t.Fatalf("stderr = %q, want bounded failure detail", stderr)
		}
	})

	t.Run("idempotency_conflict is not retried", func(t *testing.T) {
		rec := &actionRecorder{}
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec.record(r)
			writeProblem(w, http.StatusConflict, "idempotency_conflict", "This Idempotency-Key was already used with a different request body.")
		})
		h := newHarness(t, handler)
		seedSession(t, h)
		code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		if rec.count() != 1 {
			t.Fatalf("server calls = %d, want 1 (no retry on conflict)", rec.count())
		}
		stderr := strings.ToLower(h.stderr.String())
		if !strings.Contains(stderr, "conflict") || !strings.Contains(stderr, "idempotency") {
			t.Fatalf("stderr = %q, want clear idempotency conflict error", h.stderr.String())
		}
	})
}

func TestExtendUsesFreshIdempotencyKeyPerAction(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	for range 2 {
		if code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h"); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
	}
	_, _, _, keys, _, _, _ := rec.snapshot()
	if len(keys) != 2 || keys[0] == "" || keys[1] == "" || keys[0] == keys[1] {
		t.Fatalf("Idempotency-Keys = %v, want distinct keys for separate actions", keys)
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
			full := append([]string{}, args...)
			full = append(full, "--endpoint", h.server.URL)
			code := h.run(full...)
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
	methods, paths, escaped, keys, auths, bodies, _ := rec.snapshot()
	if len(methods) != 1 || methods[0] != http.MethodPost {
		t.Fatalf("methods = %v, want one POST", methods)
	}
	if paths[0] != "/api/v1/cli/promotions/GRANT#42/end" || escaped[0] != "/api/v1/cli/promotions/GRANT%2342/end" {
		t.Fatalf("path = %q escaped = %q, want escaped end endpoint", paths[0], escaped[0])
	}
	if auths[0] != "Bearer "+testAccess {
		t.Fatalf("Authorization = %q, want bearer token", auths[0])
	}
	if keys[0] == "" || len(keys[0]) > 256 {
		t.Fatalf("Idempotency-Key = %q, want 1-256 characters", keys[0])
	}
	if len(bodies[0]) != 0 {
		t.Fatalf("end request body = %q, want empty", string(bodies[0]))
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
	var result map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(h.stdout.String())), &result); err != nil {
		t.Fatalf("stdout = %q, want JSON: %v", h.stdout.String(), err)
	}
	if result["event"] != "promotion_end_requested" || result["promotionId"] != "promo-1" || result["state"] != "accepted" {
		t.Fatalf("end JSON = %v", result)
	}
	if next, _ := result["next"].(string); !strings.Contains(next, "asynchronously") {
		t.Fatalf("next = %q, want async explanation", next)
	}
}

func TestEndSurfacesEngineRefusals(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   string
		detail string
	}{
		{"not owner", http.StatusForbidden, "not_owner", "You can only end promotions you own."},
		{"unknown or foreign id", http.StatusNotFound, "promotion_not_found", "The promotion was not found."},
		{"not active", http.StatusConflict, "promotion_not_active", "Only active promotions can be ended."},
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

func TestEndRetries503WithSameKey(t *testing.T) {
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
			w.Header().Set("Retry-After", "1")
			writeProblem(w, http.StatusServiceUnavailable, "publish_failed", "The promotion end request could not be submitted. Retry the request with the same Idempotency-Key.")
			return
		}
		writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	code := h.run("end", "--endpoint", h.server.URL, "promo-1")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	_, _, _, keys, _, bodies, _ := rec.snapshot()
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("Idempotency-Keys = %v, want same key on retry", keys)
	}
	if string(bodies[0]) != string(bodies[1]) {
		t.Fatalf("bodies = %q, want identical bytes", bodies)
	}
	if sleeps := h.sleeper.durations(); len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("sleeps = %v, want [1s]", sleeps)
	}
}

func activePromotionItem(promotionID, accountName, permissionSetName, expiresAt string) map[string]any {
	return map[string]any{
		"accessRequestId":   "AR#" + promotionID,
		"requesterEmail":    "ada@example.com",
		"promotedEmail":     "ada@example.com",
		"accountId":         "267047063437",
		"accountName":       accountName,
		"permissionSetArn":  "arn:aws:sso:::permissionSet/ssoins-itest/ps-" + permissionSetName,
		"permissionSetName": permissionSetName,
		"requestedAt":       "2026-12-01T09:00:00.000Z",
		"durationSeconds":   3600,
		"reason":            "incident",
		"state":             "approved",
		"displayState":      "granted",
		"promotion": map[string]any{
			"promotionId": promotionID,
			"status":      "active",
			"startedAt":   "2026-12-01T09:00:05.000Z",
			"expiresAt":   expiresAt,
		},
	}
}

func completedPromotionItem(promotionID string) map[string]any {
	item := activePromotionItem(promotionID, "old-account", "ReadOnly", "2026-11-01T09:00:00.000Z")
	item["displayState"] = "granted"
	item["promotion"] = map[string]any{
		"promotionId": promotionID,
		"status":      "completed",
		"startedAt":   "2026-10-01T09:00:00.000Z",
		"expiresAt":   "2026-10-01T10:00:00.000Z",
		"endedAt":     "2026-10-01T09:30:00.000Z",
	}
	return item
}

func TestExtendPickerSelectsActivePromotionAndPromptsDuration(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			writeJSON(w, http.StatusOK, map[string]any{
				"items": []any{
					activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
					completedPromotionItem("promo-9"),
					activePromotionItem("promo-2", "prod", "ReadOnly", "2026-12-01T12:00:00.000Z"),
				},
				"nextCursor": nil,
			}, nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-2/extend":
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("2\n30m\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	methods, paths, _, _, _, bodies, queries := rec.snapshot()
	if len(methods) != 2 || methods[0] != http.MethodGet || methods[1] != http.MethodPost {
		t.Fatalf("requests = %v %v, want GET then POST", methods, paths)
	}
	if paths[0] != "/api/v1/cli/requests" || paths[1] != "/api/v1/cli/promotions/promo-2/extend" {
		t.Fatalf("paths = %v", paths)
	}
	query, err := url.ParseQuery(queries[0])
	if err != nil {
		t.Fatalf("parse query %q: %v", queries[0], err)
	}
	if query.Get("status") != "active" {
		t.Fatalf("requests query = %q, want status=active", queries[0])
	}
	body := decodeJSONBody(t, bodies[1])
	if body["extraDurationSeconds"] != float64(1800) {
		t.Fatalf("extend body = %v, want 1800 seconds", body)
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
			writeJSON(w, http.StatusOK, map[string]any{
				"items": []any{
					activePromotionItem("promo-3", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
				},
				"nextCursor": nil,
			}, nil)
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
	methods, paths, _, _, _, bodies, _ := rec.snapshot()
	if len(methods) != 2 || methods[0] != http.MethodGet || methods[1] != http.MethodPost {
		t.Fatalf("requests = %v %v, want GET then POST", methods, paths)
	}
	if paths[1] != "/api/v1/cli/promotions/promo-3/end" || len(bodies[1]) != 0 {
		t.Fatalf("end request path=%q body=%q, want promo-3 end with empty body", paths[1], bodies[1])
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
			writeJSON(w, http.StatusOK, map[string]any{
				"items":      []any{activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z")},
				"nextCursor": nil,
			}, nil)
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
	_, _, _, _, _, bodies, _ := rec.snapshot()
	if len(bodies) != 2 || decodeJSONBody(t, bodies[1])["extraDurationSeconds"] != float64(2700) {
		t.Fatalf("bodies = %q, want extend by 2700 seconds", bodies)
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
	_, paths, _, _, _, bodies, _ := rec.snapshot()
	if len(paths) != 1 || paths[0] != "/api/v1/cli/promotions/promo-1/extend" {
		t.Fatalf("paths = %v, want only extend (no requests picker)", paths)
	}
	if decodeJSONBody(t, bodies[0])["extraDurationSeconds"] != float64(1800) {
		t.Fatalf("extend body = %q, want 1800 seconds", bodies[0])
	}
}

func TestInteractivePickerPaginatesActivePromotions(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			if r.URL.Query().Get("cursor") == "cursor-1" {
				writeJSON(w, http.StatusOK, map[string]any{
					"items":      []any{activePromotionItem("promo-2", "prod", "ReadOnly", "2026-12-01T12:00:00.000Z")},
					"nextCursor": nil,
				}, nil)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"items":      []any{activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z")},
				"nextCursor": "cursor-1",
			}, nil)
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
	methods, paths, _, _, _, bodies, queries := rec.snapshot()
	if len(methods) != 3 || paths[2] != "/api/v1/cli/promotions/promo-2/extend" {
		t.Fatalf("requests = %v %v, want two GET pages then POST", methods, paths)
	}
	if decodeJSONBody(t, bodies[2])["extraDurationSeconds"] != float64(3600) {
		t.Fatalf("extend body = %q, want 3600 seconds", bodies[2])
	}
	first, _ := url.ParseQuery(queries[0])
	second, _ := url.ParseQuery(queries[1])
	if first.Get("status") != "active" || first.Get("cursor") != "" || second.Get("cursor") != "cursor-1" {
		t.Fatalf("queries = %q then %q, want active page then cursor page", queries[0], queries[1])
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
					writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "nextCursor": nil}, nil)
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

func TestInteractivePickerRepromptsOnInvalidInput(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			writeJSON(w, http.StatusOK, map[string]any{
				"items": []any{
					activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z"),
					activePromotionItem("promo-2", "prod", "ReadOnly", "2026-12-01T12:00:00.000Z"),
				},
				"nextCursor": nil,
			}, nil)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/cli/promotions/promo-2/extend":
			writeJSON(w, http.StatusAccepted, acceptedBody(), nil)
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, handler)
	seedSession(t, h)
	h.deps.Stdin = strings.NewReader("nope\n2\nbogus\n1h\n")
	h.deps.IsTTY = func(io.Reader) bool { return true }
	code := h.run("extend", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	_, paths, _, _, _, bodies, _ := rec.snapshot()
	if len(paths) != 2 || paths[1] != "/api/v1/cli/promotions/promo-2/extend" {
		t.Fatalf("paths = %v, want promo-2 extend", paths)
	}
	if decodeJSONBody(t, bodies[1])["extraDurationSeconds"] != float64(3600) {
		t.Fatalf("extend body = %q, want 3600 seconds", bodies[1])
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "between 1 and 2") || !strings.Contains(stdout, "invalid duration") {
		t.Fatalf("stdout = %q, want reprompt feedback", stdout)
	}
}

func TestJSONModeInteractivePromptsStayOffStdout(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cli/requests":
			writeJSON(w, http.StatusOK, map[string]any{
				"items":      []any{activePromotionItem("promo-1", "the_wilmotts", "JitGuard-Admin", "2026-12-01T11:00:00.000Z")},
				"nextCursor": nil,
			}, nil)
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
	var result map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(h.stdout.String())), &result); err != nil {
		t.Fatalf("stdout = %q, want clean JSON: %v", h.stdout.String(), err)
	}
	if result["event"] != "promotion_extend_requested" || result["promotionId"] != "promo-1" {
		t.Fatalf("result = %v", result)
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
			body := decodeJSONBody(t, recRecordRaw(t, r))
			if body["grantType"] != "refresh_token" || body["refreshToken"] != testRefresh {
				t.Errorf("refresh body = %v, want refresh_token grant", body)
			}
			mu.Lock()
			tokenCalls++
			mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"accessToken":          rotatedAccess,
				"refreshToken":         rotatedRefresh,
				"tokenType":            "Bearer",
				"accessTokenExpiresAt": "2026-12-01T10:30:00.000Z",
				"expiresInSeconds":     900,
				"sessionId":            testSessionID,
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
	seedSession(t, h)
	code := h.run("extend", "--endpoint", h.server.URL, "promo-1", "2h")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	_, _, _, keys, auths, bodies, _ := rec.snapshot()
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("Idempotency-Keys = %v, want same key across token refresh", keys)
	}
	if len(bodies) != 2 || string(bodies[0]) != string(bodies[1]) {
		t.Fatalf("bodies = %q, want identical bytes across token refresh", bodies)
	}
	if auths[0] != "Bearer "+testAccess || auths[1] != "Bearer "+rotatedAccess {
		t.Fatalf("Authorization headers = %v, want old token then refreshed token", auths)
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

func recRecordRaw(t *testing.T, r *http.Request) []byte {
	t.Helper()
	buffer := make([]byte, 0, 256)
	tmp := make([]byte, 256)
	for {
		n, err := r.Body.Read(tmp)
		if n > 0 {
			buffer = append(buffer, tmp[:n]...)
		}
		if err != nil {
			break
		}
	}
	return buffer
}

func TestExtendVersionUnsupportedExitsUpgradeRequiredWithoutRetry(t *testing.T) {
	rec := &actionRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.Header().Set("Content-Type", "application/problem+json")
		w.Header().Set("X-JitGuard-CLI-Latest-Version", "1.2.0")
		w.Header().Set("X-JitGuard-CLI-Minimum-Version", "1.0.0")
		w.WriteHeader(http.StatusUpgradeRequired)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":      "https://api.jitguard.com/problems/upgrade-required",
			"title":     "Upgrade Required",
			"status":    426,
			"detail":    "JITGuard CLI 0.1.0 is below the minimum supported version 1.0.0. Upgrade the CLI to continue.",
			"error":     "cli_version_unsupported",
			"requestId": "req-upgrade",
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
	var result map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(h.stdout.String())), &result); err != nil {
		t.Fatalf("stdout = %q, want clean JSON: %v", h.stdout.String(), err)
	}
	if result["event"] != "promotion_extend_requested" {
		t.Fatalf("result = %v", result)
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
		writeProblem(w, http.StatusServiceUnavailable, "publish_failed", "The promotion extension could not be submitted. Retry the request with the same Idempotency-Key.")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHarness(t, handler)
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
