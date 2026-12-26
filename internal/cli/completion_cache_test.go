package cli_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

func TestCompletionReadsInjectedClockOncePerInvocation(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	reads := 0
	h.deps.Now = func() time.Time {
		reads++
		return fixedNow
	}
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	if reads != 1 {
		t.Fatalf("clock reads = %d, want 1 per completion", reads)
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
	h.saveCredentials(endpoint, "session-2")
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 2 {
		t.Fatalf("option calls after switching caller = %d, want 2", optionCalls)
	}

	h.saveCredentials(endpoint, testSessionID)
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
	h.saveCredentials(otherServer.URL+"/api/v1/cli", testSessionID)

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

func TestCompletionSuppressesCredentialStoreFallbackWarning(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	h.deps.Store = nil
	h.deps.OpenStore = func(warn func(string)) (credstore.Store, error) {
		warn("OS keychain is unavailable; using fallback file")
		return h.store, nil
	}
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want store warning suppressed", h.stderr.String())
	}
}

func TestCompletionSuppressesCredentialStoreErrors(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	h.deps.Store = nil
	h.deps.OpenStore = func(func(string)) (credstore.Store, error) {
		return nil, errors.New("OS keychain is unavailable")
	}
	assertCandidates(t, runCompletion(t, h, "request", ""), nil)
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want store error suppressed", h.stderr.String())
	}
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 0 {
		t.Fatalf("option calls = %d, want 0 when credential store fails", optionCalls)
	}
}

func completionCacheFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			files = append(files, entry.Name())
		}
	}
	return files
}

func mutateCompletionCache(t *testing.T, dir string, mutate func(entry map[string]any)) {
	t.Helper()
	files := completionCacheFiles(t, dir)
	if len(files) != 1 {
		t.Fatalf("cache files = %v, want 1", files)
	}
	path := filepath.Join(dir, files[0])
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	var entry map[string]any
	if err := json.Unmarshal(data, &entry); err != nil {
		t.Fatalf("decode cache entry %s: %v", path, err)
	}
	mutate(entry)
	updated, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("encode cache entry: %v", err)
	}
	if err := os.WriteFile(path, updated, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func TestCompletionUsesDefaultCacheDirectory(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("LOCALAPPDATA", cacheRoot)
	t.Setenv("HOME", cacheRoot)
	userCache, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("UserCacheDir() error = %v", err)
	}

	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	h.deps.CompletionCacheDir = ""
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 1 {
		t.Fatalf("option calls = %d, want 1 (default cache reused)", optionCalls)
	}
	defaultDir := filepath.Join(userCache, "jitguard-cli", "completion-options")
	if files := completionCacheFiles(t, defaultDir); len(files) != 1 {
		t.Fatalf("default cache files = %v, want 1 under %s", files, defaultDir)
	}
}

func TestCompletionCacheUsesUserOnlyPermissions(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "completion-options")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Chmod(cacheDir, 0o755); err != nil {
		t.Fatalf("Chmod dir: %v", err)
	}
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	h.deps.CompletionCacheDir = cacheDir
	assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())

	files := completionCacheFiles(t, cacheDir)
	if len(files) != 1 {
		t.Fatalf("cache files = %v, want 1", files)
	}
	if runtime.GOOS == "windows" {
		return
	}
	dirInfo, err := os.Stat(cacheDir)
	if err != nil {
		t.Fatalf("Stat(%s): %v", cacheDir, err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("cache directory mode = %o, want 700", got)
	}
	fileInfo, err := os.Stat(filepath.Join(cacheDir, files[0]))
	if err != nil {
		t.Fatalf("Stat(cache file): %v", err)
	}
	if got := fileInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("cache file mode = %o, want 600", got)
	}
}

func TestCompletionIgnoresMalformedCache(t *testing.T) {
	tests := []struct {
		name    string
		corrupt func(t *testing.T, cacheDir string)
	}{
		{
			name: "invalid JSON",
			corrupt: func(t *testing.T, cacheDir string) {
				t.Helper()
				files := completionCacheFiles(t, cacheDir)
				if len(files) != 1 {
					t.Fatalf("cache files = %v, want 1", files)
				}
				if err := os.WriteFile(filepath.Join(cacheDir, files[0]), []byte("{not-json"), 0o600); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
			},
		},
		{
			name: "wrong version",
			corrupt: func(t *testing.T, cacheDir string) {
				t.Helper()
				mutateCompletionCache(t, cacheDir, func(entry map[string]any) {
					entry["version"] = 999
				})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, fixture := newCompletionHarness(t, completionOptionsFixture())
			assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
			tt.corrupt(t, h.deps.CompletionCacheDir)
			assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
			_, _, optionCalls, _, _ := fixture.snapshot()
			if optionCalls != 2 {
				t.Fatalf("option calls = %d, want 2 (malformed cache refetched)", optionCalls)
			}
		})
	}
}

func TestCompletionRefetchesUnusableCachedTimestamp(t *testing.T) {
	tests := []struct {
		name      string
		fetchedAt string
	}{
		{name: "future", fetchedAt: fixedNow.Add(time.Hour).Format(time.RFC3339Nano)},
		{name: "invalid", fetchedAt: "not-a-timestamp"},
		{name: "zero", fetchedAt: time.Time{}.Format(time.RFC3339Nano)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, fixture := newCompletionHarness(t, completionOptionsFixture())
			assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
			mutateCompletionCache(t, h.deps.CompletionCacheDir, func(entry map[string]any) {
				entry["fetchedAt"] = tt.fetchedAt
			})
			assertCandidates(t, runCompletion(t, h, "request", ""), completionAccountCandidates())
			_, _, optionCalls, _, _ := fixture.snapshot()
			if optionCalls != 2 {
				t.Fatalf("option calls = %d, want 2 (%s timestamp treated stale)", optionCalls, tt.name)
			}
		})
	}
}
