package cli_test

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/duration"
)

const (
	completionSandboxAccountID   = "111122223333"
	completionSandboxAccountName = "sandbox"
	completionSandboxARN         = "arn:aws:sso:::permissionSet/ssoins-test/ps-sandbox-admin"
	completionSandboxName        = "Sandbox-Admin"
	completionViewerMaxDuration  = 3600
	completionSandboxMaxDuration = 7200
)

var completionAllDurations = []string{
	"5m", "10m", "15m", "30m", "45m", "1h", "90m", "2h",
	"4h", "8h", "12h", "24h", "48h",
}

func completionDurationsWithin(count int) []string {
	return append([]string(nil), completionAllDurations[:count]...)
}

func completionOptionsFixture() []api.RequestOption {
	return []api.RequestOption{
		{
			AccountID:          requestAccountID,
			AccountName:        requestAccountName,
			PermissionSetARN:   requestPSARN,
			PermissionSetName:  requestPSName,
			MaxDurationSeconds: requestMaxDuration,
		},
		{
			AccountID:          requestAccountID,
			AccountName:        requestAccountName,
			PermissionSetARN:   requestViewerPSARN,
			PermissionSetName:  requestViewerPSName,
			MaxDurationSeconds: completionViewerMaxDuration,
		},
		{
			AccountID:          completionSandboxAccountID,
			AccountName:        completionSandboxAccountName,
			PermissionSetARN:   completionSandboxARN,
			PermissionSetName:  completionSandboxName,
			MaxDurationSeconds: completionSandboxMaxDuration,
		},
	}
}

func newCompletionHarness(t *testing.T, options []api.RequestOption) (*harness, *requestAPI) {
	t.Helper()
	fixture := newRequestAPI()
	fixture.options = append([]api.RequestOption(nil), options...)
	h := newRequestHarness(t, fixture)
	h.env["JITGUARD_ENDPOINT"] = h.server.URL
	return h, fixture
}

func runCompletion(t *testing.T, h *harness, args ...string) []string {
	t.Helper()
	full := append([]string{"__complete"}, args...)
	code := h.run(full...)
	if code != 0 {
		t.Fatalf("__complete exit code = %d, want 0; stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("__complete stderr = %q, want empty", h.stderr.String())
	}
	return splitCandidates(h.stdout.String())
}

func splitCandidates(raw string) []string {
	if raw == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
}

func assertCandidates(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %q, want %q", got, want)
	}
}

func TestCompletionRootCompletesVisibleSubcommands(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unauthenticated root completion must not call the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	got := runCompletion(t, h, "")
	want := []string{
		"login", "request", "logout", "devices", "status", "show", "watch",
		"history", "extend", "end", "approvals", "approve", "deny",
		"completion", "version", "help",
	}
	assertCandidates(t, got, want)
}

func TestCompletionRootFiltersSubcommandsByPrefix(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unauthenticated root completion must not call the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	assertCandidates(t, runCompletion(t, h, "req"), []string{"request"})
}

func TestCompletionRootShorthandCompletesAccounts(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "the"), []string{requestAccountName})
	assertCandidates(t, runCompletion(t, h, "267"), []string{requestAccountID})
}

func TestCompletionRequestFirstPositionalCompletesAccountIDsAndNames(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	got := runCompletion(t, h, "request", "")
	want := []string{
		completionSandboxAccountID, completionSandboxAccountName,
		requestAccountID, requestAccountName,
	}
	assertCandidates(t, got, want)
}

func TestCompletionSortsAccountsAndPermissionSetsAlphanumerically(t *testing.T) {
	h, _ := newCompletionHarness(t, []api.RequestOption{
		{
			AccountID:          "999999999999",
			AccountName:        "zeta",
			PermissionSetARN:   "arn:aws:sso:::permissionSet/ssoins-test/ps-viewer",
			PermissionSetName:  "Viewer",
			MaxDurationSeconds: 3600,
		},
		{
			AccountID:          "888888888888",
			AccountName:        "alpha",
			PermissionSetARN:   "arn:aws:sso:::permissionSet/ssoins-test/ps-admin",
			PermissionSetName:  "admin",
			MaxDurationSeconds: 3600,
		},
		{
			AccountID:          "888888888888",
			AccountName:        "alpha",
			PermissionSetARN:   "arn:aws:sso:::permissionSet/ssoins-test/ps-viewer",
			PermissionSetName:  "Viewer",
			MaxDurationSeconds: 3600,
		},
	})
	assertCandidates(t, runCompletion(t, h, "request", ""), []string{
		"888888888888", "alpha", "999999999999", "zeta",
	})
	assertCandidates(t, runCompletion(t, h, "request", "alpha", ""), []string{
		"arn:aws:sso:::permissionSet/ssoins-test/ps-admin", "admin",
		"arn:aws:sso:::permissionSet/ssoins-test/ps-viewer", "Viewer",
	})
}

func TestCompletionRequestSecondPositionalCompletesPermissionSetsForAccount(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	got := runCompletion(t, h, "request", requestAccountID, "")
	want := []string{requestPSARN, requestPSName, requestViewerPSARN, requestViewerPSName}
	assertCandidates(t, got, want)
}

func TestCompletionRequestResolvesAccountFormsForPermissionSets(t *testing.T) {
	forms := []string{requestAccountID, requestAccountName, "THE_WILMOTTS", "the_w"}
	for _, account := range forms {
		t.Run(account, func(t *testing.T) {
			h, _ := newCompletionHarness(t, completionOptionsFixture())
			got := runCompletion(t, h, "request", account, "")
			want := []string{requestPSARN, requestPSName, requestViewerPSARN, requestViewerPSName}
			assertCandidates(t, got, want)
		})
	}
}

func TestCompletionRequestPermissionSetsAreScopedToSelectedAccount(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	got := runCompletion(t, h, "request", completionSandboxAccountName, "")
	assertCandidates(t, got, []string{completionSandboxARN, completionSandboxName})
}

func TestCompletionRequestFiltersPermissionSetsByPrefix(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	got := runCompletion(t, h, "request", requestAccountID, "JitGuard-V")
	assertCandidates(t, got, []string{requestViewerPSName})
}

func TestCompletionDurationSuggestionsRespectPairMaximumAndGrammar(t *testing.T) {
	tests := []struct {
		name    string
		account string
		ps      string
		max     int
		want    []string
	}{
		{
			name:    "48 hour maximum",
			account: requestAccountID,
			ps:      requestPSName,
			max:     requestMaxDuration,
			want:    completionDurationsWithin(len(completionAllDurations)),
		},
		{
			name:    "1 hour maximum",
			account: requestAccountID,
			ps:      requestViewerPSName,
			max:     completionViewerMaxDuration,
			want:    completionDurationsWithin(6),
		},
		{
			name:    "2 hour maximum",
			account: completionSandboxAccountName,
			ps:      completionSandboxName,
			max:     completionSandboxMaxDuration,
			want:    completionDurationsWithin(8),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _ := newCompletionHarness(t, completionOptionsFixture())
			got := runCompletion(t, h, "request", tt.account, tt.ps, "")
			assertCandidates(t, got, tt.want)
			for _, candidate := range got {
				seconds, err := duration.Parse(candidate)
				if err != nil {
					t.Fatalf("duration candidate %q does not parse: %v", candidate, err)
				}
				if seconds > tt.max {
					t.Fatalf("duration candidate %q is %d seconds, above maximum %d", candidate, seconds, tt.max)
				}
			}
		})
	}
}

func TestCompletionDurationSuggestionsFilterByPrefixAndMaximum(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "request", requestAccountID, requestPSName, "2"), []string{"2h", "24h"})
	assertCandidates(t, runCompletion(t, h, "request", requestAccountID, requestViewerPSName, "2"), nil)
}

func TestCompletionRequestResolvesPermissionSetFormsForDurations(t *testing.T) {
	forms := []string{requestPSARN, requestPSName, "jitguard-admin", "JitGuard-Ad"}
	want := completionDurationsWithin(len(completionAllDurations))
	for _, permissionSet := range forms {
		t.Run(permissionSet, func(t *testing.T) {
			h, _ := newCompletionHarness(t, completionOptionsFixture())
			got := runCompletion(t, h, "request", "the_w", permissionSet, "")
			assertCandidates(t, got, want)
		})
	}
}

func TestCompletionRequestUnknownOrWrongSelectionsReturnNoCandidates(t *testing.T) {
	ambiguous := append(completionOptionsFixture(), api.RequestOption{
		AccountID:          "222233334444",
		AccountName:        "staging",
		PermissionSetARN:   "arn:aws:sso:::permissionSet/ssoins-test/ps-staging",
		PermissionSetName:  "Staging-Admin",
		MaxDurationSeconds: 3600,
	})
	tests := []struct {
		name    string
		options []api.RequestOption
		args    []string
	}{
		{name: "unknown account", args: []string{"request", "nope", ""}},
		{name: "ambiguous account", options: ambiguous, args: []string{"request", "s", ""}},
		{name: "unknown permission set", args: []string{"request", requestAccountName, "Billing", ""}},
		{name: "permission set of another account", args: []string{"request", requestAccountName, completionSandboxName, ""}},
		{name: "ambiguous permission set", args: []string{"request", requestAccountName, "JitGuard-", ""}},
		{name: "too many positionals", args: []string{"request", requestAccountID, requestPSName, "2h", ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := tt.options
			if options == nil {
				options = completionOptionsFixture()
			}
			h, _ := newCompletionHarness(t, options)
			assertCandidates(t, runCompletion(t, h, tt.args...), nil)
		})
	}
}

func TestCompletionReadsEndpointFromTypedFlags(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	h.env["JITGUARD_ENDPOINT"] = "http://127.0.0.1:1"
	got := runCompletion(t, h, "--endpoint", h.server.URL, "request", "")
	want := []string{
		completionSandboxAccountID, completionSandboxAccountName,
		requestAccountID, requestAccountName,
	}
	assertCandidates(t, got, want)
	_, _, optionCalls, _, unexpected := fixture.snapshot()
	if optionCalls != 1 {
		t.Fatalf("option calls = %d, want 1", optionCalls)
	}
	if len(unexpected) != 0 {
		t.Fatalf("unexpected requests = %v", unexpected)
	}
}

func TestCompletionAcceptsCurrentWordMarkerFromShellScripts(t *testing.T) {
	h, _ := newCompletionHarness(t, completionOptionsFixture())
	wantAccounts := []string{
		completionSandboxAccountID, completionSandboxAccountName,
		requestAccountID, requestAccountName,
	}
	assertCandidates(t, runCompletion(t, h, "request", "--current="), wantAccounts)
	assertCandidates(t, runCompletion(t, h, "--current=req"), []string{"request"})
}

func TestCompletionCompletesFlagsWithoutCallingPositions(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	assertCandidates(t, runCompletion(t, h, "request", "--r"), []string{"--reason"})
	assertCandidates(t, runCompletion(t, h, "--j"), []string{"--json"})
	assertCandidates(t, runCompletion(t, h, "--endpoint", "--current="), nil)
	_, _, optionCalls, _, _ := fixture.snapshot()
	if optionCalls != 0 {
		t.Fatalf("option calls = %d, want 0 for flag completion", optionCalls)
	}
}

func TestCompletionCompletesCompletionShellsWithoutAPI(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("completion shell candidates must not call the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	assertCandidates(t, runCompletion(t, h, "completion", ""), []string{"bash", "zsh", "fish", "powershell"})
	assertCandidates(t, runCompletion(t, h, "completion", "z"), []string{"zsh"})
}
