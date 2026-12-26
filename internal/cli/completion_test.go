package cli_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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

func TestGeneratedBashCompletionScriptPassesSyntaxCheck(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	h := newHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("completion script must not call the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	if code := h.run("completion", "bash"); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, h.stderr.String())
	}
	cmd := exec.CommandContext(t.Context(), bash, "-n")
	cmd.Stdin = strings.NewReader(h.stdout.String())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash -n error = %v\n%s", err, output)
	}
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
