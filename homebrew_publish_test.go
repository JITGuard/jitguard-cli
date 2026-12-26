package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/homebrew"
	"github.com/JITGuard/jitguard-cli/internal/release/releasetest"
)

type publishFixture struct {
	bareRepo    string
	formulaPath string
	version     string
	env         map[string]string
}

func newPublishFixture(t *testing.T) *publishFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("publish-homebrew.sh is a Unix release script")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	const version = "0.1.0"
	formula, err := homebrew.RenderFromChecksums(version, homebrew.DefaultReleaseDownloadBaseURL(), releasetest.Checksums(version))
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
	return &publishFixture{
		bareRepo:    bareRepo,
		formulaPath: formulaPath,
		version:     version,
		env: map[string]string{
			"HOME":                      t.TempDir(),
			"SHELL":                     "/bin/bash",
			"HOMEBREW_TAP_REPO_URL":     "file://" + bareRepo,
			"HOMEBREW_TAP_GITHUB_TOKEN": "",
		},
	}
}

func (p *publishFixture) run(t *testing.T, version string, env map[string]string) (int, string, string) {
	t.Helper()
	runtimeEnv := make(map[string]string, len(p.env))
	for key, value := range p.env {
		runtimeEnv[key] = value
	}
	for key, value := range env {
		runtimeEnv[key] = value
	}
	return runProcess(t, "bash", runtimeEnv, scriptPath(t, "publish-homebrew.sh"), version, p.formulaPath)
}

func (p *publishFixture) commitCount(t *testing.T) string {
	t.Helper()
	output, err := exec.CommandContext(t.Context(), "git", "--git-dir", p.bareRepo, "rev-list", "--count", "main").CombinedOutput()
	if err != nil {
		t.Fatalf("git rev-list: %v\n%s", err, output)
	}
	return strings.TrimSpace(string(output))
}

func TestPublishHomebrewScriptPublishesFormulaToTap(t *testing.T) {
	fixture := newPublishFixture(t)
	code, stdout, stderr := fixture.run(t, fixture.version, nil)
	if code != 0 {
		t.Fatalf("publish-homebrew.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	show := exec.CommandContext(t.Context(), "git", "--git-dir", fixture.bareRepo, "show", "main:Formula/jitguard.rb")
	output, err := show.CombinedOutput()
	if err != nil {
		t.Fatalf("read published formula: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), `version "0.1.0"`) || !strings.Contains(string(output), "class Jitguard < Formula") {
		t.Fatalf("published formula unexpected:\n%s", output)
	}
	logOutput, err := exec.CommandContext(t.Context(), "git", "--git-dir", fixture.bareRepo, "log", "--format=%s", "main").Output()
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	if strings.TrimSpace(string(logOutput)) != "chore(homebrew): update jitguard formula to v0.1.0" {
		t.Fatalf("commit subject = %q", strings.TrimSpace(string(logOutput)))
	}
}

func TestPublishHomebrewScriptIsIdempotent(t *testing.T) {
	fixture := newPublishFixture(t)
	if code, stdout, stderr := fixture.run(t, fixture.version, nil); code != 0 {
		t.Fatalf("first publish exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr := fixture.run(t, fixture.version, nil)
	if code != 0 || !strings.Contains(stdout, "already up to date") {
		t.Fatalf("second publish exit=%d stdout=%q stderr=%q, want idempotent success", code, stdout, stderr)
	}
	if count := fixture.commitCount(t); count != "1" {
		t.Fatalf("commit count = %s, want 1", count)
	}
}

func TestPublishHomebrewScriptSkipsPrereleaseVersions(t *testing.T) {
	fixture := newPublishFixture(t)
	code, stdout, stderr := fixture.run(t, "0.1.0-next.1", nil)
	if code != 0 || !strings.Contains(stdout, "Skipping Homebrew tap update for prerelease") {
		t.Fatalf("prerelease publish exit=%d stdout=%q stderr=%q, want skip", code, stdout, stderr)
	}
	refs, err := exec.CommandContext(t.Context(), "git", "--git-dir", fixture.bareRepo, "for-each-ref", "--format=%(refname)").Output()
	if err != nil {
		t.Fatalf("git for-each-ref: %v", err)
	}
	if strings.TrimSpace(string(refs)) != "" {
		t.Fatalf("prerelease publish wrote refs: %q", refs)
	}
}

func TestPublishHomebrewScriptRequiresTokenWithoutRepositoryOverride(t *testing.T) {
	fixture := newPublishFixture(t)
	env := map[string]string{
		"HOME":                      t.TempDir(),
		"HOMEBREW_TAP_REPO_URL":     "",
		"HOMEBREW_TAP_GITHUB_TOKEN": "",
	}
	code, stdout, stderr := fixture.run(t, fixture.version, env)
	if code == 0 || !strings.Contains(stderr, "HOMEBREW_TAP_GITHUB_TOKEN") {
		t.Fatalf("missing token exit=%d stdout=%q stderr=%q, want failure mentioning token", code, stdout, stderr)
	}
}

func TestPublishHomebrewScriptReportsCloneFailureCause(t *testing.T) {
	fixture := newPublishFixture(t)
	notARepo := t.TempDir()
	const token = "fixture-token-not-a-secret"
	env := map[string]string{
		"HOMEBREW_TAP_REPO_URL":     "file://" + notARepo,
		"HOMEBREW_TAP_GITHUB_TOKEN": token,
	}
	code, stdout, stderr := fixture.run(t, fixture.version, env)
	if code == 0 {
		t.Fatalf("clone of missing repo succeeded, stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, "failed to clone Homebrew tap repository") ||
		!strings.Contains(stderr, "does not appear to be a git repository") {
		t.Fatalf("stderr = %q, want clone failure with git cause", stderr)
	}
	if strings.Contains(stderr, token) {
		t.Fatalf("stderr leaked the tap token: %q", stderr)
	}
}

func TestPublishHomebrewScriptReportsPushFailureCause(t *testing.T) {
	fixture := newPublishFixture(t)
	hook := filepath.Join(fixture.bareRepo, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'fixture hook rejected push' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write pre-receive hook: %v", err)
	}
	const token = "fixture-token-not-a-secret"
	code, stdout, stderr := fixture.run(t, fixture.version, map[string]string{
		"HOMEBREW_TAP_GITHUB_TOKEN": token,
	})
	if code == 0 {
		t.Fatalf("push with rejecting hook succeeded, stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, "failed to push Homebrew formula") ||
		!strings.Contains(stderr, "fixture hook rejected push") {
		t.Fatalf("stderr = %q, want push failure with hook cause", stderr)
	}
	if strings.Contains(stderr, token) {
		t.Fatalf("stderr leaked the tap token: %q", stderr)
	}
}
