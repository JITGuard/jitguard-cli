package main_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
)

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
	brew, err := exec.LookPath("brew")
	if err != nil {
		t.Fatal("JITGUARD_TEST_HOMEBREW=1 but brew is not on PATH")
	}

	const version = "9.9.9"
	binary := buildFixtureBinary(t, runtime.GOOS, runtime.GOARCH, version)

	platforms := [][2]string{
		{"darwin", "amd64"},
		{"darwin", "arm64"},
		{"linux", "amd64"},
		{"linux", "arm64"},
	}
	files := map[string][]byte{}
	checksumLines := []string{}
	for _, platform := range platforms {
		name := fmt.Sprintf("jitguard_%s_%s_%s.zip", version, platform[0], platform[1])
		payload := []byte("fixture for " + platform[0] + "/" + platform[1])
		if platform[0] == runtime.GOOS && platform[1] == runtime.GOARCH {
			payload = binary
		}
		archive := zipReleaseFixture(t, "jitguard", payload)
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

	tapName := fmt.Sprintf("jitguardtest%x/tap", time.Now().UnixNano())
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

	brewEnv := installerEnv(map[string]string{
		"HOMEBREW_NO_AUTO_UPDATE":                "1",
		"HOMEBREW_NO_ANALYTICS":                  "1",
		"HOMEBREW_NO_ENV_HINTS":                  "1",
		"HOMEBREW_NO_INSTALL_CLEANUP":            "1",
		"HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK": "1",
		"HOMEBREW_NO_AUTOREMOVE":                 "1",
		// Homebrew 7+ stores tap trust outside the tap; isolate it per test.
		"XDG_CONFIG_HOME": t.TempDir(),
	})
	runBrew := func(args ...string) (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, brew, args...)
		cmd.Env = brewEnv
		output, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("brew %v: %v\n%s", args, err, output)
			}
		}
		return code, string(output)
	}

	t.Cleanup(func() {
		_, _ = runBrew("uninstall", "--formula", tapName+"/jitguard")
		_, _ = runBrew("untap", tapName)
	})

	if code, output := runBrew("tap", tapName, "file://"+tapRepo); code != 0 {
		t.Fatalf("brew tap failed (exit %d):\n%s", code, output)
	}
	if code, output := runBrew("trust", tapName); code != 0 {
		// Older Homebrew versions do not require tap trust.
		if !strings.Contains(strings.ToLower(output), "unknown command") {
			t.Fatalf("brew trust failed (exit %d):\n%s", code, output)
		}
	}
	if code, output := runBrew("install", tapName+"/jitguard"); code != 0 {
		t.Fatalf("brew install formula failed (exit %d):\n%s\nformula:\n%s", code, output, formula)
	}
	prefixOutput, err := exec.CommandContext(t.Context(), brew, "--prefix").Output()
	if err != nil {
		t.Fatalf("brew --prefix: %v", err)
	}
	installedPath := filepath.Join(strings.TrimSpace(string(prefixOutput)), "bin", "jitguard")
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
	if code, output := runBrew("test", tapName+"/jitguard"); code != 0 {
		t.Fatalf("brew test jitguard failed (exit %d):\n%s", code, output)
	}
}
