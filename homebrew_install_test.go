package main_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/homebrew"
	"github.com/JITGuard/jitguard-cli/internal/release"
)

const homebrewTestTap = "jitguardtest/tap"

func runBrewCommand(brew string, env map[string]string, timeout time.Duration, args ...string) (int, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, brew, args...)
	cmd.Env = installerEnv(env)
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return 1, string(output), fmt.Errorf("brew %v timed out: %w", args, ctx.Err())
	}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return 1, string(output), fmt.Errorf("brew %v: %w", args, err)
		}
		return exitErr.ExitCode(), string(output), nil
	}
	return 0, string(output), nil
}

func newIsolatedHomebrew(t *testing.T) (string, string, map[string]string) {
	t.Helper()
	realBrew, err := exec.LookPath("brew")
	if err != nil {
		t.Fatal("JITGUARD_TEST_HOMEBREW=1 but brew is not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	repoOutput, err := exec.CommandContext(ctx, realBrew, "--repository").Output()
	if err != nil {
		t.Fatalf("brew --repository: %v", err)
	}
	repo := strings.TrimSpace(string(repoOutput))

	prefixDir := filepath.Join(t.TempDir(), "homebrew")
	for _, dir := range []string{"bin", "Cellar", "opt", "etc", "Library/Taps", "var/homebrew/linked"} {
		if err := os.MkdirAll(filepath.Join(prefixDir, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatalf("create isolated Homebrew dir: %v", err)
		}
	}
	brewScript, err := os.ReadFile(filepath.Join(repo, "bin", "brew"))
	if err != nil {
		t.Fatalf("read Homebrew brew script: %v", err)
	}
	if err := os.WriteFile(filepath.Join(prefixDir, "bin", "brew"), brewScript, 0o755); err != nil {
		t.Fatalf("write isolated brew script: %v", err)
	}
	if err := os.Symlink(filepath.Join(repo, "Library", "Homebrew"), filepath.Join(prefixDir, "Library", "Homebrew")); err != nil {
		t.Fatalf("link Homebrew library: %v", err)
	}

	env := map[string]string{
		"HOME":                                   t.TempDir(),
		"HOMEBREW_NO_AUTO_UPDATE":                "1",
		"HOMEBREW_NO_ANALYTICS":                  "1",
		"HOMEBREW_NO_ENV_HINTS":                  "1",
		"HOMEBREW_NO_INSTALL_CLEANUP":            "1",
		"HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK": "1",
		"HOMEBREW_NO_AUTOREMOVE":                 "1",
		"HOMEBREW_NO_INSTALL_FROM_API":           "1",
		"HOMEBREW_CACHE":                         t.TempDir(),
		"HOMEBREW_TEMP":                          t.TempDir(),
		"HOMEBREW_LOGS":                          t.TempDir(),
		"XDG_CONFIG_HOME":                        t.TempDir(),
		"XDG_CACHE_HOME":                         t.TempDir(),
		"XDG_DATA_HOME":                          t.TempDir(),
		"PATH":                                   filepath.Join(prefixDir, "bin") + ":" + os.Getenv("PATH"),
	}
	return filepath.Join(prefixDir, "bin", "brew"), prefixDir, env
}

func TestHomebrewFormulaInstalls(t *testing.T) {
	if os.Getenv("JITGUARD_TEST_HOMEBREW") != "1" {
		t.Skip("set JITGUARD_TEST_HOMEBREW=1 in a Homebrew-enabled job to install the rendered formula")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skipf("Homebrew formula only supports macOS and Linux, not %s", runtime.GOOS)
	}
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skipf("unsupported architecture %s", runtime.GOARCH)
	}

	brew, prefixDir, brewEnv := newIsolatedHomebrew(t)
	const version = "9.9.9"
	spec := release.Spec()
	binary := buildFixtureBinary(t, runtime.GOOS, runtime.GOARCH, version)

	files := map[string][]byte{}
	checksumLines := []string{}
	for _, platform := range spec.HomebrewPlatforms() {
		name := spec.ArchiveName(version, platform)
		payload := []byte("fixture for " + platform.String())
		if platform.OS == runtime.GOOS && platform.Arch == runtime.GOARCH {
			payload = binary
		}
		archive := zipReleaseFixture(t, spec.Binary, payload)
		files[name] = archive
		digest := sha256.Sum256(archive)
		checksumLines = append(checksumLines, fmt.Sprintf("%s  %s", hex.EncodeToString(digest[:]), name))
	}
	checksums := []byte(strings.Join(checksumLines, "\n") + "\n")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/v" + version + "/"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, prefix)
		data, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
	}))
	defer server.Close()

	formula, err := homebrew.RenderFromChecksums(version, server.URL, checksums)
	if err != nil {
		t.Fatalf("render formula: %v", err)
	}

	tapRepo := filepath.Join(t.TempDir(), "homebrew-tap")
	if err := os.MkdirAll(filepath.Join(tapRepo, "Formula"), 0o755); err != nil {
		t.Fatalf("mkdir tap formula dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tapRepo, "Formula", "jitguard.rb"), []byte(formula), 0o644); err != nil {
		t.Fatalf("write tap formula: %v", err)
	}
	for _, args := range [][]string{
		{"init", "--quiet", "-b", "main"},
		{"config", "user.name", "JITGuard Test"},
		{"config", "user.email", "test@jitguard.local"},
		{"add", "Formula/jitguard.rb"},
		{"commit", "--quiet", "-m", "test: add jitguard formula"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", tapRepo}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, output)
		}
	}

	runBrew := func(timeout time.Duration, args ...string) (int, string) {
		code, output, err := runBrewCommand(brew, brewEnv, timeout, args...)
		if err != nil {
			t.Fatalf("brew %v: %v\n%s", args, err, output)
		}
		return code, output
	}

	t.Cleanup(func() {
		_, _, _ = runBrewCommand(brew, brewEnv, 60*time.Second, "uninstall", "--formula", homebrewTestTap+"/jitguard")
		_, _, _ = runBrewCommand(brew, brewEnv, 60*time.Second, "untap", homebrewTestTap)
	})

	if code, output := runBrew(120*time.Second, "tap", homebrewTestTap, "file://"+tapRepo); code != 0 {
		t.Fatalf("brew tap failed (exit %d):\n%s", code, output)
	}
	if code, output := runBrew(120*time.Second, "trust", homebrewTestTap); code != 0 {
		if !strings.Contains(strings.ToLower(output), "unknown command") {
			t.Fatalf("brew trust failed (exit %d):\n%s", code, output)
		}
	}
	if code, output := runBrew(180*time.Second, "install", homebrewTestTap+"/jitguard"); code != 0 {
		t.Fatalf("brew install formula failed (exit %d):\n%s\nformula:\n%s", code, output, formula)
	}
	code, prefixOutput := runBrew(30*time.Second, "--prefix")
	if code != 0 {
		t.Fatalf("brew --prefix failed (exit %d):\n%s", code, prefixOutput)
	}
	physicalPrefix, err := filepath.EvalSymlinks(prefixDir)
	if err != nil {
		t.Fatalf("resolve isolated prefix: %v", err)
	}
	if got := strings.TrimSpace(prefixOutput); got != physicalPrefix {
		t.Fatalf("brew --prefix = %q, want isolated prefix %q", got, physicalPrefix)
	}
	installedPath := filepath.Join(physicalPrefix, "bin", "jitguard")
	info, err := os.Stat(installedPath)
	if err != nil {
		t.Fatalf("homebrew-installed jitguard missing at %s: %v", installedPath, err)
	}
	if info.IsDir() {
		t.Fatalf("%s is a directory", installedPath)
	}
	versionCmd := exec.CommandContext(t.Context(), installedPath, "version", "--json")
	versionOutput, err := versionCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("homebrew-installed jitguard version failed: %v\n%s", err, versionOutput)
	}
	var body map[string]string
	if err := json.Unmarshal(versionOutput, &body); err != nil {
		t.Fatalf("jitguard version output = %q: %v", versionOutput, err)
	}
	if body["version"] != version {
		t.Fatalf("homebrew-installed version = %q, want %q", body["version"], version)
	}
	if code, output := runBrew(60*time.Second, "test", homebrewTestTap+"/jitguard"); code != 0 {
		t.Fatalf("brew test jitguard failed (exit %d):\n%s", code, output)
	}
}
