package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/homebrew"
)

func TestPublishHomebrewScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("publish-homebrew.sh is a Unix release script")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	version := "0.1.0"
	checksums := strings.Join([]string{
		"1111111111111111111111111111111111111111111111111111111111111111  jitguard_0.1.0_darwin_amd64.zip",
		"2222222222222222222222222222222222222222222222222222222222222222  jitguard_0.1.0_darwin_arm64.zip",
		"3333333333333333333333333333333333333333333333333333333333333333  jitguard_0.1.0_linux_amd64.zip",
		"4444444444444444444444444444444444444444444444444444444444444444  jitguard_0.1.0_linux_arm64.zip",
	}, "\n") + "\n"
	formula, err := homebrew.RenderFromChecksums(version, homebrew.DefaultReleaseDownloadBaseURL, []byte(checksums))
	if err != nil {
		t.Fatalf("render formula: %v", err)
	}
	formulaPath := filepath.Join(t.TempDir(), "jitguard.rb")
	if err := os.WriteFile(formulaPath, []byte(formula), 0o644); err != nil {
		t.Fatalf("write formula: %v", err)
	}

	bareRepo := filepath.Join(t.TempDir(), "homebrew-tap.git")
	initCmd := exec.CommandContext(t.Context(), "git", "init", "--bare", "--quiet", bareRepo)
	if output, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, output)
	}
	env := map[string]string{
		"HOME":                      t.TempDir(),
		"HOMEBREW_TAP_REPO_URL":     "file://" + bareRepo,
		"HOMEBREW_TAP_GITHUB_TOKEN": "",
	}
	script := scriptPath(t, "publish-homebrew.sh")

	code, stdout, stderr := runProcess(t, "bash", env, script, version, formulaPath)
	if code != 0 {
		t.Fatalf("publish-homebrew.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	show := exec.CommandContext(t.Context(), "git", "--git-dir", bareRepo, "show", "main:Formula/jitguard.rb")
	output, err := show.CombinedOutput()
	if err != nil {
		t.Fatalf("read published formula: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), `version "0.1.0"`) || !strings.Contains(string(output), "class Jitguard < Formula") {
		t.Fatalf("published formula unexpected:\n%s", output)
	}
	logOutput, err := exec.CommandContext(t.Context(), "git", "--git-dir", bareRepo, "log", "--format=%s", "main").Output()
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	if strings.TrimSpace(string(logOutput)) != "chore(homebrew): update jitguard formula to v0.1.0" {
		t.Fatalf("commit subject = %q", strings.TrimSpace(string(logOutput)))
	}

	code, stdout, stderr = runProcess(t, "bash", env, script, version, formulaPath)
	if code != 0 || !strings.Contains(stdout, "already up to date") {
		t.Fatalf("second publish exit=%d stdout=%q stderr=%q, want idempotent success", code, stdout, stderr)
	}

	code, stdout, stderr = runProcess(t, "bash", env, script, "0.1.0-next.1", formulaPath)
	if code != 0 || !strings.Contains(stdout, "Skipping Homebrew tap update for prerelease") {
		t.Fatalf("prerelease publish exit=%d stdout=%q stderr=%q, want skip", code, stdout, stderr)
	}
	countOutput, err := exec.CommandContext(t.Context(), "git", "--git-dir", bareRepo, "rev-list", "--count", "main").Output()
	if err != nil {
		t.Fatalf("git rev-list: %v", err)
	}
	if strings.TrimSpace(string(countOutput)) != "1" {
		t.Fatalf("commit count = %s, want 1", strings.TrimSpace(string(countOutput)))
	}

	missingEnv := map[string]string{
		"HOME":                      t.TempDir(),
		"HOMEBREW_TAP_REPO_URL":     "",
		"HOMEBREW_TAP_GITHUB_TOKEN": "",
	}
	code, stdout, stderr = runProcess(t, "bash", missingEnv, script, version, formulaPath)
	if code == 0 || !strings.Contains(stderr, "HOMEBREW_TAP_GITHUB_TOKEN") {
		t.Fatalf("missing token exit=%d stdout=%q stderr=%q, want failure mentioning token", code, stdout, stderr)
	}
}
