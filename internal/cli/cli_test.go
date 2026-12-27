package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/cli"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
	"github.com/zalando/go-keyring"
)

const (
	testVersion   = "0.1.0"
	testAccess    = "jgi_cli_at_secret-access-token"
	testRefresh   = "jgi_cli_rt_secret-refresh-token"
	testUserCode  = "ABCD-EFGH"
	testPhrase    = "amber-otter-harbor"
	testDevice    = "jgi_cli_dc_secret-device-code"
	testSessionID = "session-1"
)

var fixedNow = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

type fakeStore struct {
	mu         sync.Mutex
	byEndpoint map[string]credstore.Credentials
	saved      []credstore.Credentials
	saveErr    error
}

func newFakeStore() *fakeStore {
	return &fakeStore{byEndpoint: map[string]credstore.Credentials{}}
}

func (f *fakeStore) Save(_ context.Context, credentials credstore.Credentials) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saveErr != nil {
		return f.saveErr
	}
	if f.byEndpoint == nil {
		f.byEndpoint = map[string]credstore.Credentials{}
	}
	f.byEndpoint[credentials.Endpoint] = credentials
	f.saved = append(f.saved, credentials)
	return nil
}

func (f *fakeStore) Load(_ context.Context, endpoint string) (credstore.Credentials, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	credentials, ok := f.byEndpoint[endpoint]
	if !ok {
		return credstore.Credentials{}, credstore.ErrNotFound
	}
	return credentials, nil
}

func (f *fakeStore) Delete(_ context.Context, endpoint string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.byEndpoint, endpoint)
	return nil
}

func (f *fakeStore) snapshot() (creds credstore.Credentials, saves int, present bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.saved) > 0 {
		creds = f.saved[len(f.saved)-1]
	}
	return creds, len(f.saved), len(f.byEndpoint) > 0
}

type fakeSleeper struct {
	mu     sync.Mutex
	sleeps []time.Duration
	onWait func(context.Context, time.Duration) error
}

func (f *fakeSleeper) Sleep(ctx context.Context, duration time.Duration) error {
	f.mu.Lock()
	f.sleeps = append(f.sleeps, duration)
	onWait := f.onWait
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if onWait != nil {
		return onWait(ctx, duration)
	}
	return nil
}

func (f *fakeSleeper) durations() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.sleeps...)
}

type fakeKeyMinter struct {
	mu   sync.Mutex
	keys []string
	next int
	err  error
}

func (f *fakeKeyMinter) mint() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	if f.next < len(f.keys) {
		key := f.keys[f.next]
		f.next++
		return key, nil
	}
	f.next++
	return fmt.Sprintf("test-idempotency-key-%d", f.next), nil
}

func (f *fakeKeyMinter) set(keys ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append([]string(nil), keys...)
	f.next = 0
}

func (f *fakeKeyMinter) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

type harness struct {
	t       *testing.T
	server  *httptest.Server
	deps    cli.Deps
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	store   *fakeStore
	sleeper *fakeSleeper
	keys    *fakeKeyMinter
	env     map[string]string
	now     time.Time
}

func newHarness(t *testing.T, handler http.Handler) *harness {
	t.Helper()
	h := &harness{
		t:       t,
		server:  httptest.NewServer(handler),
		store:   newFakeStore(),
		sleeper: &fakeSleeper{},
		keys:    &fakeKeyMinter{},
		env:     map[string]string{},
		now:     fixedNow,
	}
	t.Cleanup(h.server.Close)
	h.deps = cli.Deps{
		Version:            testVersion,
		Getenv:             func(key string) string { return h.env[key] },
		Hostname:           func() (string, error) { return "laptop-1", nil },
		Platform:           "linux/amd64",
		HTTPClient:         h.server.Client(),
		Store:              h.store,
		Sleep:              h.sleeper.Sleep,
		Now:                func() time.Time { return h.now },
		NewIdempotencyKey:  h.keys.mint,
		CompletionCacheDir: filepath.Join(t.TempDir(), "completion-options"),
	}
	return h
}

func (h *harness) run(args ...string) int {
	h.t.Helper()
	h.stdout.Reset()
	h.stderr.Reset()
	h.deps.Stdout = &h.stdout
	h.deps.Stderr = &h.stderr
	return cli.New(h.deps).Run(context.Background(), args)
}

func writeJSON(w http.ResponseWriter, status int, body any, headers map[string]string) {
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func testProblem(status int, code api.ErrorCode, detail string) api.Problem {
	return api.Problem{
		Type:      "https://api.jitguard.com/problems/test",
		Title:     http.StatusText(status),
		Status:    status,
		Detail:    detail,
		Error:     code,
		RequestID: "req-test",
	}
}

func writeProblem(w http.ResponseWriter, status int, code api.ErrorCode, detail string) {
	writeProblemResponse(w, testProblem(status, code, detail))
}

func writeProblemResponse(w http.ResponseWriter, body api.Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(body.Status)
	_ = json.NewEncoder(w).Encode(body)
}

func deviceBody(deviceCode, userCode, phrase string) api.DeviceAuthorizationResponse {
	return api.DeviceAuthorizationResponse{
		DeviceCode:          deviceCode,
		UserCode:            userCode,
		Phrase:              phrase,
		ExpiresInSeconds:    120,
		PollIntervalSeconds: 2,
		ExpiresAt:           time.Date(2026, 12, 1, 10, 2, 0, 0, time.UTC),
	}
}

func tokenBody(sessionID string) api.TokenResponse {
	return api.TokenResponse{
		AccessToken:          testAccess,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
		ExpiresInSeconds:     900,
		SessionID:            sessionID,
	}
}

type tokenRequestBody struct {
	GrantType    string `json:"grantType"`
	DeviceCode   string `json:"deviceCode,omitempty"`
	RefreshToken string `json:"refreshToken,omitempty"`
}

type loginEvent struct {
	Event         string `json:"event"`
	UserCode      string `json:"userCode"`
	Phrase        string `json:"phrase"`
	Instruction   string `json:"instruction"`
	SessionID     string `json:"sessionId"`
	ExpiresAt     string `json:"expiresAt"`
	Reason        string `json:"reason"`
	ReissueNumber int    `json:"reissueNumber"`
}

func decodeRequestBody[T any](t *testing.T, r *http.Request) T {
	t.Helper()
	var body T
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Errorf("decode request body: %v", err)
	}
	return body
}

type loginRecorder struct {
	mu             sync.Mutex
	deviceCalls    int
	tokenCalls     int
	deviceBodies   []api.DeviceAuthorizationRequest
	tokenBodies    []tokenRequestBody
	userAgents     []string
	versionHeaders []string
}

func newApprovalHandler(t *testing.T, pendingPolls int) (http.Handler, *loginRecorder) {
	t.Helper()
	rec := &loginRecorder{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.userAgents = append(rec.userAgents, r.Header.Get("User-Agent"))
		rec.versionHeaders = append(rec.versionHeaders, r.Header.Get("X-JitGuard-CLI-Version"))
		rec.mu.Unlock()
		headers := versionHeaders(testVersion, testVersion)
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			body := decodeRequestBody[api.DeviceAuthorizationRequest](t, r)
			rec.mu.Lock()
			rec.deviceCalls++
			rec.deviceBodies = append(rec.deviceBodies, body)
			rec.mu.Unlock()
			writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), headers)
		case "/api/v1/cli/auth/token":
			body := decodeRequestBody[tokenRequestBody](t, r)
			rec.mu.Lock()
			rec.tokenCalls++
			call := rec.tokenCalls
			rec.tokenBodies = append(rec.tokenBodies, body)
			rec.mu.Unlock()
			if call <= pendingPolls {
				writeProblemWithHeaders(w, http.StatusBadRequest, "authorization_pending", "The enrolment is still awaiting confirmation", headers)
				return
			}
			writeJSON(w, http.StatusOK, tokenBody(testSessionID), headers)
		default:
			http.NotFound(w, r)
		}
	})
	return handler, rec
}

func TestLoginEnrolsDeviceAndPollsUntilApproval(t *testing.T) {
	handler, rec := newApprovalHandler(t, 1)
	h := newHarness(t, handler)
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	rec.mu.Lock()
	devices, tokens := rec.deviceCalls, rec.tokenCalls
	deviceBodies := append([]api.DeviceAuthorizationRequest(nil), rec.deviceBodies...)
	tokenBodies := append([]tokenRequestBody(nil), rec.tokenBodies...)
	userAgents := append([]string(nil), rec.userAgents...)
	versionHeaders := append([]string(nil), rec.versionHeaders...)
	rec.mu.Unlock()
	if devices != 1 || tokens != 2 {
		t.Fatalf("device calls = %d, token calls = %d, want 1 and 2", devices, tokens)
	}
	if len(deviceBodies) != 1 || deviceBodies[0].DeviceLabel != "laptop-1" || deviceBodies[0].Platform != "linux/amd64" || deviceBodies[0].CLIVersion != testVersion {
		t.Fatalf("device request bodies = %+v", deviceBodies)
	}
	if len(tokenBodies) != 2 {
		t.Fatalf("token bodies = %+v, want 2 polls", tokenBodies)
	}
	for i, got := range tokenBodies {
		if got.GrantType != "device_code" || got.DeviceCode != testDevice {
			t.Fatalf("token poll %d body = %+v", i, got)
		}
	}
	sleeps := h.sleeper.durations()
	if len(sleeps) != 2 || sleeps[0] != 2*time.Second || sleeps[1] != 2*time.Second {
		t.Fatalf("sleeps = %v, want [2s 2s]", sleeps)
	}
	if len(userAgents) != 3 || len(versionHeaders) != 3 {
		t.Fatalf("request header counts = %d and %d, want 3 and 3", len(userAgents), len(versionHeaders))
	}
	for i := range userAgents {
		if userAgents[i] != "jitguard-cli/"+testVersion {
			t.Fatalf("request %d User-Agent = %q, want jitguard-cli/%s", i, userAgents[i], testVersion)
		}
		if versionHeaders[i] != testVersion {
			t.Fatalf("request %d X-JitGuard-CLI-Version = %q, want %s", i, versionHeaders[i], testVersion)
		}
	}
}

func TestLoginStoresCredentialsOnApproval(t *testing.T) {
	handler, _ := newApprovalHandler(t, 1)
	h := newHarness(t, handler)
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	creds, saves, present := h.store.snapshot()
	if !present || saves != 1 {
		t.Fatalf("store present = %v, saves = %d, want true and 1", present, saves)
	}
	want := credstore.Credentials{
		Endpoint:             h.server.URL + "/api/v1/cli",
		SessionID:            testSessionID,
		AccessToken:          testAccess,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
	}
	if !reflect.DeepEqual(creds, want) {
		t.Fatalf("stored credentials = %+v, want %+v", creds, want)
	}
}

func TestLoginPrintsEnrolmentInstructionAndSuccessWithoutLeakingTokens(t *testing.T) {
	handler, _ := newApprovalHandler(t, 1)
	h := newHarness(t, handler)
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	stdout := h.stdout.String()
	for _, want := range []string{"/jit enroll " + testUserCode, testUserCode, testPhrase, "Logged in"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, testAccess) || strings.Contains(stdout, testRefresh) || strings.Contains(h.stderr.String(), testAccess) || strings.Contains(h.stderr.String(), testRefresh) {
		t.Fatalf("token leaked to output: stdout=%q stderr=%q", stdout, h.stderr.String())
	}
	if strings.Contains(stdout, "newer JITGuard CLI") {
		t.Fatalf("version warning polluted stdout: %q", stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestLoginSlowDownBacksOffByFiveSeconds(t *testing.T) {
	var mu sync.Mutex
	tokenCalls := 0
	var tokenBodies []tokenRequestBody
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), nil)
		case "/api/v1/cli/auth/token":
			body := decodeRequestBody[tokenRequestBody](t, r)
			mu.Lock()
			tokenCalls++
			call := tokenCalls
			tokenBodies = append(tokenBodies, body)
			mu.Unlock()
			if call == 1 {
				writeProblem(w, http.StatusBadRequest, "slow_down", "Polling too fast; wait for the advertised interval")
				return
			}
			writeJSON(w, http.StatusOK, tokenBody(testSessionID), nil)
		}
	})

	h := newHarness(t, handler)
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	mu.Lock()
	tokens := tokenCalls
	mu.Unlock()
	if tokens != 2 {
		t.Fatalf("token calls = %d, want 2", tokens)
	}
	if len(tokenBodies) != 2 || tokenBodies[0].DeviceCode != testDevice || tokenBodies[1].DeviceCode != testDevice {
		t.Fatalf("token bodies = %+v, want same device code", tokenBodies)
	}
	sleeps := h.sleeper.durations()
	if len(sleeps) != 2 || sleeps[0] != 2*time.Second || sleeps[1] != 7*time.Second {
		t.Fatalf("sleeps = %v, want [2s 7s] (advertised interval, then +5s slow_down)", sleeps)
	}
	if _, saves, present := h.store.snapshot(); !present || saves != 1 {
		t.Fatalf("credentials not saved after slow_down recovery: present=%v saves=%d", present, saves)
	}
}

func TestLoginExpiryReissuesAndReprintsNewCode(t *testing.T) {
	var mu sync.Mutex
	deviceCalls := 0
	tokenCalls := 0
	var deviceBodies []api.DeviceAuthorizationRequest
	userCodes := []string{"AAAA-AAAA", "BBBB-BBBB"}
	phrases := []string{"first-phrase-here", "second-phrase-here"}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			body := decodeRequestBody[api.DeviceAuthorizationRequest](t, r)
			mu.Lock()
			call := deviceCalls
			deviceCalls++
			deviceBodies = append(deviceBodies, body)
			mu.Unlock()
			writeJSON(w, http.StatusOK, deviceBody(fmt.Sprintf("device-%d", call+1), userCodes[call], phrases[call]), nil)
		case "/api/v1/cli/auth/token":
			mu.Lock()
			tokenCalls++
			call := tokenCalls
			mu.Unlock()
			if call == 1 {
				writeProblem(w, http.StatusBadRequest, "expired_token", "The enrolment code has expired. Run jitguard login again.")
				return
			}
			writeJSON(w, http.StatusOK, tokenBody(testSessionID), nil)
		}
	})

	h := newHarness(t, handler)
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	mu.Lock()
	devices, tokens := deviceCalls, tokenCalls
	mu.Unlock()
	if devices != 2 || tokens != 2 {
		t.Fatalf("device calls = %d, token calls = %d, want 2 and 2", devices, tokens)
	}
	if len(deviceBodies) != 2 || !reflect.DeepEqual(deviceBodies[0], deviceBodies[1]) {
		t.Fatalf("device request bodies = %+v, want identical metadata on reissue", deviceBodies)
	}
	if !reflect.DeepEqual(h.sleeper.durations(), []time.Duration{2 * time.Second, 2 * time.Second}) {
		t.Fatalf("sleeps = %v, want one interval per poll", h.sleeper.durations())
	}
	stdout := h.stdout.String()
	for _, want := range []string{
		"/jit enroll AAAA-AAAA", phrases[0],
		"/jit enroll BBBB-BBBB", phrases[1],
		"expired", "new code",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, testAccess) || strings.Contains(stdout, testRefresh) {
		t.Fatalf("token leaked to stdout: %q", stdout)
	}
	if _, saves, present := h.store.snapshot(); !present || saves != 1 {
		t.Fatalf("credentials not saved once after eventual approval: present=%v saves=%d", present, saves)
	}
}

func TestLoginExpiryStopsAfterBoundedReissues(t *testing.T) {
	var mu sync.Mutex
	deviceCalls := 0
	tokenCalls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			mu.Lock()
			call := deviceCalls
			deviceCalls++
			mu.Unlock()
			writeJSON(w, http.StatusOK, deviceBody(
				fmt.Sprintf("device-%d", call+1),
				fmt.Sprintf("CODE-%04d", call+1),
				fmt.Sprintf("phrase-%d", call+1),
			), nil)
		case "/api/v1/cli/auth/token":
			mu.Lock()
			tokenCalls++
			mu.Unlock()
			writeProblem(w, http.StatusBadRequest, "expired_token", "The enrolment code has expired. Run jitguard login again.")
		}
	})

	h := newHarness(t, handler)
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	mu.Lock()
	devices, tokens := deviceCalls, tokenCalls
	mu.Unlock()
	if devices != 4 || tokens != 4 {
		t.Fatalf("device calls = %d, token calls = %d, want 4 and 4 (initial code + 3 reissues)", devices, tokens)
	}
	stderr := h.stderr.String()
	if !strings.Contains(strings.ToLower(stderr), "expired") || !strings.Contains(stderr, "jitguard login") {
		t.Fatalf("stderr = %q, want clear expiry and next-step message", stderr)
	}
	if _, saves, present := h.store.snapshot(); present || saves != 0 {
		t.Fatalf("credentials stored despite expiry: present=%v saves=%d", present, saves)
	}
	if strings.Contains(h.stdout.String(), testAccess) || strings.Contains(stderr, testAccess) {
		t.Fatalf("token leaked on expiry: stdout=%q stderr=%q", h.stdout.String(), stderr)
	}
}

func TestLoginAccessDeniedFailsClearlyWithoutStoring(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), nil)
		case "/api/v1/cli/auth/token":
			writeProblem(w, http.StatusBadRequest, "access_denied", "The enrolment was refused.")
		}
	})
	h := newHarness(t, handler)
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "denied") || !strings.Contains(stderr, "Slack") {
		t.Fatalf("stderr = %q, want clear access denied message", stderr)
	}
	if _, saves, present := h.store.snapshot(); present || saves != 0 {
		t.Fatalf("credentials stored after access_denied: present=%v saves=%d", present, saves)
	}
}

func TestLoginVersionWarningGoesToStderrAndKeepsJSONClean(t *testing.T) {
	newHandler := func() http.Handler {
		tokenCalls := 0
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			headers := versionHeaders("0.2.0", "0.1.0")
			switch r.URL.Path {
			case "/api/v1/cli/auth/device":
				writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), headers)
			case "/api/v1/cli/auth/token":
				tokenCalls++
				if tokenCalls == 1 {
					writeProblemWithHeaders(w, http.StatusBadRequest, "authorization_pending", "still pending", headers)
					return
				}
				writeJSON(w, http.StatusOK, tokenBody(testSessionID), headers)
			}
		})
	}

	t.Run("human", func(t *testing.T) {
		h := newHarness(t, newHandler())
		code := h.run("login", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "newer JITGuard CLI") || !strings.Contains(stderr, "0.2.0") {
			t.Fatalf("stderr = %q, want newer-version warning", stderr)
		}
		if strings.Count(stderr, "newer JITGuard CLI") != 1 {
			t.Fatalf("stderr warning count = %d, want 1: %q", strings.Count(stderr, "newer JITGuard CLI"), stderr)
		}
		if strings.Contains(h.stdout.String(), "newer JITGuard CLI") {
			t.Fatalf("version warning polluted stdout: %q", h.stdout.String())
		}
	})

	t.Run("json", func(t *testing.T) {
		h := newHarness(t, newHandler())
		code := h.run("login", "--json", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		lines := nonEmptyLines(h.stdout.String())
		if len(lines) != 2 {
			t.Fatalf("stdout JSON lines = %d, want 2: %q", len(lines), h.stdout.String())
		}
		var events []loginEvent
		for _, line := range lines {
			var event loginEvent
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatalf("stdout line is not valid JSON: %q: %v", line, err)
			}
			events = append(events, event)
		}
		if events[0].Event != "device_authorization" || events[0].UserCode != testUserCode || events[0].Phrase != testPhrase || events[0].Instruction != "/jit enroll "+testUserCode {
			t.Fatalf("first JSON event = %+v", events[0])
		}
		if events[1].Event != "logged_in" || events[1].SessionID != testSessionID {
			t.Fatalf("second JSON event = %+v", events[1])
		}
		stdout := h.stdout.String()
		if strings.Contains(stdout, testAccess) || strings.Contains(stdout, testRefresh) {
			t.Fatalf("tokens leaked into JSON stdout: %q", stdout)
		}
		if strings.Contains(stdout, "newer JITGuard CLI") || strings.Contains(stdout, "Warning:") {
			t.Fatalf("warning leaked into JSON stdout: %q", stdout)
		}
		if !strings.Contains(h.stderr.String(), "newer JITGuard CLI") {
			t.Fatalf("stderr = %q, want version warning on stderr", h.stderr.String())
		}
	})
}

func TestLoginHTTP426PrintsUpgradeInstructionAndExitsNonZero(t *testing.T) {
	tests := []struct {
		name      string
		failToken bool
	}{
		{name: "device authorization", failToken: false},
		{name: "token poll", failToken: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.failToken && r.URL.Path == "/api/v1/cli/auth/device" {
					writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), nil)
					return
				}
				if r.URL.Path != "/api/v1/cli/auth/device" && r.URL.Path != "/api/v1/cli/auth/token" {
					http.NotFound(w, r)
					return
				}
				writeProblemWithHeaders(
					w,
					http.StatusUpgradeRequired,
					"cli_version_unsupported",
					"JITGuard CLI 0.1.0 is below the minimum supported version 1.0.0. Upgrade the CLI to continue.",
					versionHeaders("1.2.0", "1.0.0"),
				)
			})
			h := newHarness(t, handler)
			code := h.run("login", "--endpoint", h.server.URL)
			if code != 4 {
				t.Fatalf("exit code = %d, want 4; stderr=%q", code, h.stderr.String())
			}
			stderr := h.stderr.String()
			for _, want := range []string{"minimum supported version 1.0.0", "1.2.0", "Upgrade"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
				}
			}
			if _, saves, present := h.store.snapshot(); present || saves != 0 {
				t.Fatalf("credentials stored after 426: present=%v saves=%d", present, saves)
			}
			if strings.Contains(h.stdout.String(), testAccess) || strings.Contains(stderr, testAccess) {
				t.Fatalf("token leaked on 426: stdout=%q stderr=%q", h.stdout.String(), stderr)
			}
		})
	}

	t.Run("json mode keeps stdout empty", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeProblemWithHeaders(
				w,
				http.StatusUpgradeRequired,
				"cli_version_unsupported",
				"below minimum",
				versionHeaders("1.2.0", "1.0.0"),
			)
		})
		h := newHarness(t, handler)
		code := h.run("--json", "login", "--endpoint", h.server.URL)
		if code != 4 {
			t.Fatalf("exit code = %d, want 4; stderr=%q", code, h.stderr.String())
		}
		if h.stdout.Len() != 0 {
			t.Fatalf("stdout = %q, want empty on refused login", h.stdout.String())
		}
		if !strings.Contains(h.stderr.String(), "minimum supported version 1.0.0") {
			t.Fatalf("stderr = %q, want upgrade instruction", h.stderr.String())
		}
	})
}

func TestLoginKeyringAndFileFallbackStorage(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), nil)
		case "/api/v1/cli/auth/token":
			writeJSON(w, http.StatusOK, tokenBody(testSessionID), nil)
		}
	})

	t.Run("keyring", func(t *testing.T) {
		ring := newTestKeyring()
		h := newHarness(t, handler)
		h.deps.Store = credstore.NewKeyringStore(ring, credstore.ServiceName)
		code := h.run("login", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		if len(ring.items) != 1 {
			t.Fatalf("keyring items = %d, want 1", len(ring.items))
		}
		if h.stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want no fallback warning when keyring works", h.stderr.String())
		}
		var stored credstore.Credentials
		for _, secret := range ring.items {
			if err := json.Unmarshal([]byte(secret), &stored); err != nil {
				t.Fatalf("keyring secret decode: %v", err)
			}
		}
		if stored.Endpoint != h.server.URL+"/api/v1/cli" || stored.SessionID != testSessionID || stored.AccessToken != testAccess || stored.RefreshToken != testRefresh {
			t.Fatalf("keyring credentials = %+v", stored)
		}
	})

	t.Run("file fallback", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
		ring := newTestKeyring()
		ring.getErr = errors.New("secret service is unavailable: no session bus")
		h := newHarness(t, handler)
		h.deps.Store = nil
		h.deps.OpenStore = func(warn func(string)) (credstore.Store, error) {
			return credstore.OpenWith(warn, ring, path)
		}
		code := h.run("login", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "Warning:") || !strings.Contains(stderr, "OS keychain is unavailable") || !strings.Contains(stderr, path) {
			t.Fatalf("stderr = %q, want visible fallback warning with path", stderr)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat(%s) error = %v", path, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("fallback file mode = %o, want 600", got)
		}
		if len(ring.items) != 0 {
			t.Fatalf("keyring items = %d, want 0 on fallback", len(ring.items))
		}
	})
}

func TestLoginNetworkErrorsAreClearAndBounded(t *testing.T) {
	t.Run("unreachable endpoint", func(t *testing.T) {
		h := newHarness(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		h.server.Close()
		code := h.run("login", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "could not reach JITGuard") {
			t.Fatalf("stderr = %q, want clear unreachable error", h.stderr.String())
		}
		if _, saves, present := h.store.snapshot(); present || saves != 0 {
			t.Fatalf("credentials stored after network failure: present=%v saves=%d", present, saves)
		}
	})

	t.Run("poll transport failure is bounded", func(t *testing.T) {
		var mu sync.Mutex
		tokenCalls := 0
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/cli/auth/device":
				writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), nil)
			case "/api/v1/cli/auth/token":
				mu.Lock()
				tokenCalls++
				mu.Unlock()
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
		})
		h := newHarness(t, handler)
		code := h.run("login", "--endpoint", h.server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
		}
		mu.Lock()
		calls := tokenCalls
		mu.Unlock()
		if calls != 3 {
			t.Fatalf("token calls = %d, want 3 (initial + 2 retries)", calls)
		}
		stderr := h.stderr.String()
		if !strings.Contains(stderr, "could not reach JITGuard") || !strings.Contains(stderr, "3 network attempts") {
			t.Fatalf("stderr = %q, want bounded network failure message", stderr)
		}
		if _, saves, present := h.store.snapshot(); present || saves != 0 {
			t.Fatalf("credentials stored after network failures: present=%v saves=%d", present, saves)
		}
	})
}

func TestLoginStorageFailureExitsNonZeroWithoutLeakingTokens(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), nil)
		case "/api/v1/cli/auth/token":
			writeJSON(w, http.StatusOK, tokenBody(testSessionID), nil)
		}
	})
	h := newHarness(t, handler)
	h.store.saveErr = errors.New("keychain is locked")
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, h.stderr.String())
	}
	stderr := h.stderr.String()
	if !strings.Contains(stderr, "credentials could not be stored") || !strings.Contains(stderr, "keychain is locked") {
		t.Fatalf("stderr = %q, want clear storage failure", stderr)
	}
	if strings.Contains(stderr, testAccess) || strings.Contains(stderr, testRefresh) || strings.Contains(h.stdout.String(), testAccess) || strings.Contains(h.stdout.String(), testRefresh) {
		t.Fatalf("token leaked on storage failure: stdout=%q stderr=%q", h.stdout.String(), stderr)
	}
}

func TestLoginEndpointOverrideFromEnvironmentAndFlag(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), nil)
		case "/api/v1/cli/auth/token":
			writeJSON(w, http.StatusOK, tokenBody(testSessionID), nil)
		default:
			http.NotFound(w, r)
		}
	})

	t.Run("environment", func(t *testing.T) {
		h := newHarness(t, handler)
		h.env["JITGUARD_ENDPOINT"] = h.server.URL
		code := h.run("login")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
		if _, saves, _ := h.store.snapshot(); saves != 1 {
			t.Fatalf("store saves = %d, want 1", saves)
		}
	})

	t.Run("flag overrides environment", func(t *testing.T) {
		h := newHarness(t, handler)
		h.env["JITGUARD_ENDPOINT"] = "http://127.0.0.1:1"
		code := h.run("login", "--endpoint", h.server.URL)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
		}
	})
}

func TestLoginRejectsTokenFlagsAndPositionalArguments(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server must not be called on usage error: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})

	t.Run("token flag is undefined", func(t *testing.T) {
		h := newHarness(t, handler)
		code := h.run("login", "--access-token", "leak", "--endpoint", h.server.URL)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "flag provided but not defined") {
			t.Fatalf("stderr = %q, want unknown flag error", h.stderr.String())
		}
	})

	t.Run("positional argument", func(t *testing.T) {
		h := newHarness(t, handler)
		code := h.run("login", "extra", "--endpoint", h.server.URL)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stderr.String(), "does not accept positional arguments") {
			t.Fatalf("stderr = %q, want usage error", h.stderr.String())
		}
	})
}

func TestLoginInterruptedExitCode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/cli/auth/device":
			writeJSON(w, http.StatusOK, deviceBody(testDevice, testUserCode, testPhrase), nil)
		default:
			writeProblem(w, http.StatusBadRequest, "authorization_pending", "pending")
		}
	})
	h := newHarness(t, handler)
	h.sleeper.onWait = func(context.Context, time.Duration) error {
		cancel()
		return context.Canceled
	}
	h.deps.Stdout = &h.stdout
	h.deps.Stderr = &h.stderr
	code := cli.New(h.deps).Run(ctx, []string{"login", "--endpoint", h.server.URL})
	if code != 130 {
		t.Fatalf("exit code = %d, want 130; stderr=%q", code, h.stderr.String())
	}
	if _, saves, present := h.store.snapshot(); present || saves != 0 {
		t.Fatalf("credentials stored after interruption: present=%v saves=%d", present, saves)
	}
}

func TestVersionCommand(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("version")
	if code != 0 || strings.TrimSpace(h.stdout.String()) != "jitguard "+testVersion {
		t.Fatalf("version: code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestVersionCommandJSON(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("--json", "version")
	if code != 0 {
		t.Fatalf("json version: code=%d stderr=%q", code, h.stderr.String())
	}
	var body struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(h.stdout.Bytes(), &body); err != nil {
		t.Fatalf("version --json stdout = %q: %v", h.stdout.String(), err)
	}
	if body.Version != testVersion {
		t.Fatalf("version JSON = %+v", body)
	}
}

func TestHelpListsCommands(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("help")
	if code != 0 || !strings.Contains(h.stdout.String(), "login") {
		t.Fatalf("help: code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
}

func TestHelpFlagPrintsRootUsage(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("--help")
	if code != 0 || !strings.Contains(h.stdout.String(), "Usage: jitguard") {
		t.Fatalf("--help: code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
}

func TestLoginHelpPrintsCommandUsage(t *testing.T) {
	h := newHarness(t, noServerHandler(t))
	code := h.run("login", "--help")
	if code != 0 || !strings.Contains(h.stdout.String(), "jitguard login") {
		t.Fatalf("login --help: code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
}

func nonEmptyLines(value string) []string {
	var lines []string
	for _, line := range strings.Split(value, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

type testKeyring struct {
	items  map[string]string
	getErr error
}

func newTestKeyring() *testKeyring {
	return &testKeyring{items: map[string]string{}}
}

func (k *testKeyring) key(service, user string) string { return service + "\x00" + user }

func (k *testKeyring) Get(service, user string) (string, error) {
	if k.getErr != nil {
		return "", k.getErr
	}
	value, ok := k.items[k.key(service, user)]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return value, nil
}

func (k *testKeyring) Set(service, user, secret string) error {
	k.items[k.key(service, user)] = secret
	return nil
}

func (k *testKeyring) Delete(service, user string) error {
	delete(k.items, k.key(service, user))
	return nil
}

func TestLoginUpdatesCodeCountdownWhileWaitingInTTY(t *testing.T) {
	handler, _ := newApprovalHandler(t, 1)
	h := newHarness(t, handler)
	h.deps.IsTTY = func(io.Reader) bool { return true }
	h.sleeper.onWait = func(_ context.Context, duration time.Duration) error {
		h.now = h.now.Add(duration)
		return nil
	}
	code := h.run("login", "--endpoint", h.server.URL)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q stdout=%q", code, h.stderr.String(), h.stdout.String())
	}
	stdout := h.stdout.String()
	for _, want := range []string{
		"Waiting for approval (code expires in 2m0s)...",
		"\rWaiting for approval (code expires in 1m59s)...",
		"\rWaiting for approval (code expires in 1m58s)...",
		"\rWaiting for approval (code expires in 1m57s)...",
		"\rWaiting for approval (code expires in 1m56s)...",
		"...   \nLogged in.",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	sleeps := h.sleeper.durations()
	wantSleeps := []time.Duration{time.Second, time.Second, time.Second, time.Second}
	if !reflect.DeepEqual(sleeps, wantSleeps) {
		t.Fatalf("sleeps = %v, want %v", sleeps, wantSleeps)
	}
}
