package cli_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCompletionCommandPrintsScriptsForAllShells(t *testing.T) {
	tests := []struct {
		name  string
		shell string
		file  string
	}{
		{name: "bash", shell: "bash", file: "jitguard.bash"},
		{name: "zsh", shell: "zsh", file: "jitguard.zsh"},
		{name: "fish", shell: "fish", file: "jitguard.fish"},
		{name: "powershell", shell: "powershell", file: "jitguard.ps1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("completion script must not call the API: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}))
			want, err := os.ReadFile(filepath.Join("testdata", "completion", tt.file))
			if err != nil {
				t.Fatalf("read snapshot %s: %v", tt.file, err)
			}
			code := h.run("completion", tt.shell)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
			}
			if got := h.stdout.String(); got != string(want) {
				t.Fatalf("completion %s script mismatch\n--- got ---\n%s\n--- want ---\n%s", tt.shell, got, string(want))
			}
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", h.stderr.String())
			}
		})
	}
}

func TestGeneratedCompletionScriptPassesShellSyntaxCheck(t *testing.T) {
	tests := []struct {
		name   string
		shell  string
		binary string
	}{
		{name: "bash", shell: "bash", binary: "bash"},
		{name: "zsh", shell: "zsh", binary: "zsh"},
		{name: "fish", shell: "fish", binary: "fish"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			binary, err := exec.LookPath(tt.binary)
			if err != nil {
				t.Skipf("%s is not installed", tt.binary)
			}
			script := generatedCompletionScript(t, tt.shell)
			cmd := exec.CommandContext(t.Context(), binary, "-n")
			cmd.Stdin = strings.NewReader(script)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s -n error = %v\n%s", tt.binary, err, output)
			}
		})
	}
}

func TestGeneratedPowerShellCompletionScriptParses(t *testing.T) {
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh is not installed")
	}
	scriptPath := filepath.Join(t.TempDir(), "completion.ps1")
	if err := os.WriteFile(scriptPath, []byte(generatedCompletionScript(t, "powershell")), 0o600); err != nil {
		t.Fatalf("write completion script: %v", err)
	}
	parserPath := filepath.Join(t.TempDir(), "parse.ps1")
	parser := `$tokens = $null
$errors = $null
[System.Management.Automation.Language.Parser]::ParseFile($args[0], [ref]$tokens, [ref]$errors) | Out-Null
if ($errors.Count -gt 0) {
    $errors | ForEach-Object { Write-Error $_.Message }
    exit 1
}`
	if err := os.WriteFile(parserPath, []byte(parser), 0o600); err != nil {
		t.Fatalf("write parser script: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoProfile", "-NonInteractive", "-File", parserPath, scriptPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("PowerShell parse error = %v\n%s", err, output)
	}
}

func TestCompletionReadsEndpointFromInlineFlag(t *testing.T) {
	h, fixture := newCompletionHarness(t, completionOptionsFixture())
	h.env["JITGUARD_ENDPOINT"] = "http://127.0.0.1:1"
	got := runCompletion(t, h, "--endpoint="+h.server.URL, "request", "")
	assertCandidates(t, got, completionAccountCandidates())
	_, _, optionCalls, _, unexpected := fixture.snapshot()
	if optionCalls != 1 {
		t.Fatalf("option calls = %d, want 1", optionCalls)
	}
	if len(unexpected) != 0 {
		t.Fatalf("unexpected requests = %v", unexpected)
	}
}

func TestGeneratedBashCompletionReconstructsArguments(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	tests := []struct {
		name string
		line string
		want []string
	}{
		{
			name: "ARN and account tokens keep colons and equals",
			line: "jitguard request 267047063437 arn:aws:sso:::permissionSet/ssoins-test/ps-admin ",
			want: []string{"__complete", "request", "267047063437", "arn:aws:sso:::permissionSet/ssoins-test/ps-admin", "--current="},
		},
		{
			name: "endpoint equals form",
			line: "jitguard --endpoint=http://host request ",
			want: []string{"__complete", "--endpoint=http://host", "request", "--current="},
		},
		{
			name: "endpoint with URL and quoted current word",
			line: "jitguard --endpoint http://host request \"the_w",
			want: []string{"__complete", "--endpoint", "http://host", "request", "--current=the_w"},
		},
	}
	scriptPath := filepath.Join(t.TempDir(), "completion.bash")
	script := generatedCompletionScript(t, "bash")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatalf("write completion script: %v", err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capturePath := filepath.Join(t.TempDir(), "args.txt")
			runnerPath := filepath.Join(t.TempDir(), "runner.bash")
			runner := `set -u
COMP_LINE="$TEST_LINE"
COMP_POINT=${#COMP_LINE}
jitguard() {
  printf '%s\n' "$@" > "$JITGUARD_CAPTURE"
}
source "$JITGUARD_SCRIPT"
_jitguard_completion
`
			if err := os.WriteFile(runnerPath, []byte(runner), 0o600); err != nil {
				t.Fatalf("write runner: %v", err)
			}
			cmd := exec.CommandContext(t.Context(), bash, runnerPath)
			cmd.Env = append(os.Environ(),
				"TEST_LINE="+tt.line,
				"JITGUARD_CAPTURE="+capturePath,
				"JITGUARD_SCRIPT="+scriptPath,
			)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("bash runner error = %v\n%s", err, output)
			}
			data, err := os.ReadFile(capturePath)
			if err != nil {
				t.Fatalf("read captured arguments: %v", err)
			}
			got := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			if len(data) == 0 {
				got = nil
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("captured args for %q = %q, want %q", tt.line, got, tt.want)
			}
		})
	}
}

func TestGeneratedPowerShellCompletionUnwrapsQuotedArguments(t *testing.T) {
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh is not installed")
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "completion.ps1")
	if err := os.WriteFile(scriptPath, []byte(generatedCompletionScript(t, "powershell")), 0o600); err != nil {
		t.Fatalf("write completion script: %v", err)
	}
	capturePath := filepath.Join(dir, "args.txt")
	runnerPath := filepath.Join(dir, "runner.ps1")
	runner := `$ErrorActionPreference = 'Stop'
function global:jitguard {
    Set-Content -Path $env:JITGUARD_CAPTURE -Value $args
    return 'candidate-one'
}
. $env:JITGUARD_SCRIPT
$line = 'jitguard --endpoint "http://host" request ''the_wilmotts'' '
$tokens = $null
$errors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseInput($line, [ref]$tokens, [ref]$errors)
if ($errors.Count -gt 0) { Write-Error 'parse failed'; exit 1 }
$commandAst = $ast.EndBlock.Statements[0].PipelineElements[0]
$results = @(__jitguard_complete '' $commandAst $line.Length)
if ($results.Count -ne 1 -or $results[0].CompletionText -ne 'candidate-one') { Write-Error 'unexpected completions'; exit 1 }
`
	if err := os.WriteFile(runnerPath, []byte(runner), 0o600); err != nil {
		t.Fatalf("write runner: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoProfile", "-NonInteractive", "-File", runnerPath)
	cmd.Env = append(os.Environ(),
		"JITGUARD_SCRIPT="+scriptPath,
		"JITGUARD_CAPTURE="+capturePath,
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pwsh runner error = %v\n%s", err, output)
	}
	data, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read captured arguments: %v", err)
	}
	got := strings.Fields(strings.ReplaceAll(string(data), "\r\n", "\n"))
	want := []string{"__complete", "--endpoint", "http://host", "request", "the_wilmotts", "--current="}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("captured pwsh args = %q, want %q (raw %q)", got, want, string(data))
	}
}

func TestFishCompletionScriptQuotesTokens(t *testing.T) {
	if !strings.Contains(generatedCompletionScript(t, "fish"), `command jitguard __complete "$tokens" "--current=$current"`) {
		t.Fatal("fish completion must quote $tokens to prevent glob expansion")
	}
}

func generatedCompletionScript(t *testing.T, shell string) string {
	t.Helper()
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("completion script must not call the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	if code := h.run("completion", shell); code != 0 {
		t.Fatalf("completion %s exit code = %d, want 0; stderr=%q", shell, code, h.stderr.String())
	}
	return h.stdout.String()
}

func TestCompletionCommandHelpDocumentsShellsAndInstallation(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("completion help must not call the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	code := h.run("completion", "--help")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	for _, want := range []string{
		"Usage: jitguard completion <bash|zsh|fish|powershell>",
		"bash",
		"zsh",
		"fish",
		"powershell",
		"PowerShell 6+",
		"Windows PowerShell 5.1",
		"__complete",
		"/api/v1/cli/request-options",
		"-help",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("completion help = %q, want it to contain %q", stdout, want)
		}
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", h.stderr.String())
	}
}

func TestCompletionCommandRejectsUnsupportedShell(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "missing shell", args: []string{"completion"}},
		{name: "unsupported shell", args: []string{"completion", "tcsh"}},
		{name: "too many shells", args: []string{"completion", "bash", "zsh"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("completion usage error must not call the API: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}))
			code := h.run(tt.args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2; stderr=%q", code, h.stderr.String())
			}
			if h.stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", h.stdout.String())
			}
			if !strings.Contains(h.stderr.String(), "Usage: jitguard completion") {
				t.Fatalf("stderr = %q, want completion usage", h.stderr.String())
			}
		})
	}
}

func TestHelpListsCompletionButHidesInternalCompleteCommand(t *testing.T) {
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("help must not call the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	if code := h.run("help"); code != 0 {
		t.Fatalf("help exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	stdout := h.stdout.String()
	if !strings.Contains(stdout, "completion") {
		t.Fatalf("help = %q, want completion command listed", stdout)
	}
	if strings.Contains(stdout, "__complete") {
		t.Fatalf("help = %q, must not expose hidden __complete command", stdout)
	}
}
