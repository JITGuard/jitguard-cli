package cli_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

func completionAccountCandidates() []string {
	return []string{
		requestAccountID, requestAccountName,
		completionSandboxAccountID, completionSandboxAccountName,
	}
}

func saveCompletionCredentials(t *testing.T, h *harness, endpoint, sessionID string) {
	t.Helper()
	err := h.store.Save(context.Background(), credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            sessionID,
		AccessToken:          testAccess,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: fixedNow.Add(15 * time.Minute),
	})
	if err != nil {
		t.Fatalf("save completion credentials: %v", err)
	}
}

func TestCompletionCachesOptionsAcrossInvocations(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, optionCalls, _, unexpected := fixture.snapshot()
	if optionCalls != 1 {
		t.Fatalf("option calls = %d, want 1 (second completion uses cache)", optionCalls)
	}
	if len(unexpected) != 0 {
		t.Fatalf("unexpected requests = %v", unexpected)
	}
}

func TestCompletionCacheExpiresAfterTTLWithInjectedClock(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	h.now = h.now.Add(59 * time.Second)
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 1 {
		t.Fatalf("option calls after 59s = %d, want 1 (cache still fresh)", optionCalls)
	}

	h.now = h.now.Add(2 * time.Second)
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, optionCalls, _, _ = fixture.snapshot()
	if optionCalls != 2 {
		t.Fatalf("option calls after 61s = %d, want 2 (cache expired)", optionCalls)
	}
}

func TestCompletionCacheHonoursInjectedTTL(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	h.deps.CompletionCacheTTL = 10 * time.Second
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	h.now = h.now.Add(11 * time.Second)
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 2 {
		t.Fatalf("option calls = %d, want 2 after injected TTL expired", optionCalls)
	}
}

func TestCompletionCacheIsScopedPerCaller(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	endpoint := h.server.URL + "/api/v1/cli"
	saveCompletionCredentials(t, h, endpoint, "session-2")
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 2 {
		t.Fatalf("option calls after switching caller = %d, want 2", optionCalls)
	}

	saveCompletionCredentials(t, h, endpoint, testSessionID)
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, optionCalls, _, _ = fixture.snapshot()
	if optionCalls != 2 {
		t.Fatalf("option calls after returning to first caller = %d, want 2 (cached)", optionCalls)
	}
}

func TestCompletionCacheIsScopedPerEndpoint(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())

	otherOptions := []api.RequestOption{{
		AccountID:          completionSandboxAccountID,
		AccountName:        completionSandboxAccountName,
		PermissionSetARN:   completionSandboxARN,
		PermissionSetName:  completionSandboxName,
		MaxDurationSeconds: 7200,
	}}
	otherFixture := newRequestAPI()
	otherFixture.t = t
	otherFixture.options = otherOptions
	otherServer := httptest.NewServer(otherFixture)
	t.Cleanup(otherServer.Close)
	saveCompletionCredentials(t, h, otherServer.URL+"/api/v1/cli", testSessionID)

	h.env["JITGUARD_ENDPOINT"] = otherServer.URL
	assertCandidates(t, runCompletion(t, h, "request", ""), []string{completionSandboxAccountID, completionSandboxAccountName})
	_, _, otherCalls, _, _ := otherFixture.snapshot()
	if otherCalls != 1 {
		t.Fatalf("other endpoint option calls = %d, want 1", otherCalls)
	}

	h.env["JITGUARD_ENDPOINT"] = h.server.URL
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, firstCalls, _, _ := fixture.snapshot()
	if firstCalls != 1 {
		t.Fatalf("first endpoint option calls = %d, want 1 (cached per endpoint)", firstCalls)
	}
}

func TestCompletionOfflineWithoutCacheReturnsNoCandidates(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	h.server.Close()
	assertCandidates(t, runCompletion(t, h, "request", ""), nil)
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 0 {
		t.Fatalf("option calls = %d, want 0 for closed server", optionCalls)
	}
}

func TestCompletionOfflineUsesFreshCache(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	h.server.Close()
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
}

func TestCompletionOfflineAfterExpiryReturnsNoCandidates(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	h.now = h.now.Add(61 * time.Second)
	h.server.Close()
	assertCandidates(t, runCompletion(t, h, "request", ""), nil)
}

func TestCompletionUnauthenticatedFallsBackSilently(t *testing.T) {
	fixture := newRequestAPI()
	fixture.options = completionOptionsFixture()
	h := newHarness(t, fixture)
	h.env["JITGUARD_ENDPOINT"] = h.server.URL
	assertCandidates(t, runCompletion(t, h, "request", ""), nil)
	_, _, optionCalls, _, unexpected := fixture.snapshot()
	if optionCalls != 0 {
		t.Fatalf("option calls = %d, want 0 without credentials", optionCalls)
	}
	if len(unexpected) != 0 {
		t.Fatalf("unexpected requests = %v", unexpected)
	}
}

func TestCompletionAPIErrorFallsBackSilently(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	fixture.optionsHandler = func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusInternalServerError, api.ErrorCode("internal_error"), "request options unavailable")
	}
	assertCandidates(t, runCompletion(t, h, "request", ""), nil)
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want no error text in candidates", h.stdout.String())
	}
}

func TestCompletionRecoversAfterAPIError(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	fixture.optionsHandler = func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusInternalServerError, api.ErrorCode("internal_error"), "request options unavailable")
	}
	assertCandidates(t, runCompletion(t, h, "request", ""), nil)
	fixture.optionsHandler = nil
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
}

func TestCompletionSuppressesVersionWarnings(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	fixture.optionsHandler = func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, api.RequestOptionsResponse{Options: completionOptionsFixture()}, map[string]string{
			"X-JitGuard-CLI-Latest-Version":  "9.9.9",
			"X-JitGuard-CLI-Minimum-Version": testVersion,
		})
	}
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want no version warning in completion output", h.stderr.String())
	}
}

func TestCompletionSuppressesCredentialStoreWarningsAndErrors(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	h.deps.Store = nil
	h.deps.OpenStore = func(warn func(string)) (credstore.Store, error) {
		warn("OS keychain is unavailable; using fallback file")
		return newFakeStore(), nil
	}
	assertCandidates(t, runCompletion(t, h, "request", ""), nil)
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want store warning suppressed", h.stderr.String())
	}
}
