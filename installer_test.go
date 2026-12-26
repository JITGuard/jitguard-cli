package main_test

import (
	"archive/zip"
	"bytes"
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
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/release"
)

const (
	installerFixtureVersion    = "1.2.3"
	installerFixtureTag        = "v1.2.3"
	installerFixturePassphrase = "test-passphrase"
	installerContainerImage    = "ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09"
)

type installerFixture struct {
	t           *testing.T
	spec        release.Manifest
	version     string
	tag         string
	platform    release.Platform
	gnupgHome   string
	fingerprint string
	files       map[string][]byte
	mu          sync.Mutex
	server      *httptest.Server
	baseURL     string
}

func (f *installerFixture) archiveFile() string {
	return f.spec.ArchiveName(f.version, f.platform)
}

func (f *installerFixture) checksumFile() string {
	return f.spec.ChecksumName(f.version)
}

func (f *installerFixture) signatureFile() string {
	return f.spec.SignatureName(f.version)
}

func (f *installerFixture) publicKeyFile() string {
	return f.spec.SigningKeyAsset
}

func (f *installerFixture) binaryName() string {
	if f.platform.OS == "windows" {
		return f.spec.Binary + ".exe"
	}
	return f.spec.Binary
}

func installerEnv(overrides map[string]string) []string {
	canonical := func(key string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(key)
		}
		return key
	}
	values := map[string]string{}
	names := map[string]string{}
	add := func(key, value string) {
		c := canonical(key)
		values[c] = value
		names[c] = key
	}
	for _, item := range os.Environ() {
		parts := strings.SplitN(item, "=", 2)
		if len(parts) == 2 {
			add(parts[0], parts[1])
		}
	}
	overrideKeys := make([]string, 0, len(overrides))
	for key := range overrides {
		overrideKeys = append(overrideKeys, key)
	}
	sort.Strings(overrideKeys)
	for _, key := range overrideKeys {
		add(key, overrides[key])
	}
	keys := make([]string, 0, len(values))
	for c := range values {
		keys = append(keys, c)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, c := range keys {
		env = append(env, names[c]+"="+values[c])
	}
	return env
}

func buildFixtureBinary(t *testing.T, goos, goarch, version string) []byte {
	t.Helper()
	name := "jitguard"
	if goos == "windows" {
		name += ".exe"
	}
	out := filepath.Join(t.TempDir(), name)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-ldflags", "-s -w -X main.version="+version, "-o", out, ".")
	cmd.Env = installerEnv(map[string]string{
		"GOOS":        goos,
		"GOARCH":      goarch,
		"CGO_ENABLED": "0",
	})
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build fixture binary: %v\n%s", err, output)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read fixture binary: %v", err)
	}
	return data
}

func zipReleaseFixture(t *testing.T, binaryName string, binary []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	header := &zip.FileHeader{Name: binaryName, Method: zip.Deflate}
	header.SetMode(0o755)
	writer, err := zw.CreateHeader(header)
	if err != nil {
		t.Fatalf("create zip entry: %v", err)
	}
	if _, err := writer.Write(binary); err != nil {
		t.Fatalf("write zip entry: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func runFixtureGPG(t *testing.T, gnupgHome string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "gpg", args...)
	cmd.Env = installerEnv(map[string]string{"GNUPGHOME": gnupgHome})
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gpg %v failed: %v\n%s", args, err, output)
	}
	return output
}

func newInstallerFixture(t *testing.T) *installerFixture {
	t.Helper()
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not available")
	}
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skipf("unsupported test architecture %s", runtime.GOARCH)
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skipf("unsupported test OS %s", runtime.GOOS)
	}

	gnupgHome := filepath.Join(t.TempDir(), "gnupg")
	if err := os.MkdirAll(gnupgHome, 0o700); err != nil {
		t.Fatalf("mkdir gnupg home: %v", err)
	}
	runFixtureGPG(t, gnupgHome,
		"--batch", "--no-tty", "--pinentry-mode", "loopback", "--passphrase", installerFixturePassphrase,
		"--quick-generate-key", "JITGuard Test Signing <test@jitguard.local>", "ed25519", "sign", "1d",
	)
	listing := runFixtureGPG(t, gnupgHome, "--batch", "--with-colons", "--list-secret-keys")
	fingerprint := ""
	for _, line := range strings.Split(string(listing), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) > 9 && fields[0] == "fpr" {
			fingerprint = fields[9]
			break
		}
	}
	if fingerprint == "" {
		t.Fatal("could not determine test GPG fingerprint")
	}
	publicKey := runFixtureGPG(t, gnupgHome, "--batch", "--armor", "--export", fingerprint)

	spec := release.Spec()
	platform := release.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	fixture := &installerFixture{
		t:           t,
		spec:        spec,
		version:     installerFixtureVersion,
		tag:         installerFixtureTag,
		platform:    platform,
		gnupgHome:   gnupgHome,
		fingerprint: fingerprint,
		files:       map[string][]byte{},
	}
	binary := buildFixtureBinary(t, runtime.GOOS, runtime.GOARCH, installerFixtureVersion)
	archive := zipReleaseFixture(t, fixture.binaryName(), binary)
	digest := sha256.Sum256(archive)
	checksums := fmt.Sprintf("%s  %s\n%s  jitguard_%s_freebsd_amd64.zip\n",
		hex.EncodeToString(digest[:]), fixture.archiveFile(), strings.Repeat("0", 64), fixture.version)
	fixture.files[fixture.archiveFile()] = archive
	fixture.files[fixture.publicKeyFile()] = publicKey
	fixture.setChecksumsAndSign(t, []byte(checksums))
	return fixture
}

func (f *installerFixture) clone() *installerFixture {
	copyFixture := &installerFixture{
		t:           f.t,
		spec:        f.spec,
		version:     f.version,
		tag:         f.tag,
		platform:    f.platform,
		gnupgHome:   f.gnupgHome,
		fingerprint: f.fingerprint,
		files:       make(map[string][]byte, len(f.files)),
	}
	for name, data := range f.files {
		copyFixture.files[name] = append([]byte(nil), data...)
	}
	return copyFixture
}

func (f *installerFixture) setChecksumsAndSign(t *testing.T, content []byte) {
	t.Helper()
	tempDir := t.TempDir()
	checksumPath := filepath.Join(tempDir, f.checksumFile())
	if err := os.WriteFile(checksumPath, content, 0o600); err != nil {
		t.Fatalf("write checksum fixture: %v", err)
	}
	signaturePath := filepath.Join(tempDir, f.signatureFile())
	runFixtureGPG(t, f.gnupgHome,
		"--batch", "--no-tty", "--yes", "--pinentry-mode", "loopback", "--passphrase", installerFixturePassphrase,
		"--local-user", f.fingerprint, "--detach-sign", "--output", signaturePath, checksumPath,
	)
	signature, err := os.ReadFile(signaturePath)
	if err != nil {
		t.Fatalf("read signature fixture: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[f.checksumFile()] = append([]byte(nil), content...)
	f.files[f.signatureFile()] = signature
}

func (f *installerFixture) setFile(name string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[name] = append([]byte(nil), data...)
}

func (f *installerFixture) removeFile(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, name)
}

func (f *installerFixture) getFile(name string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[name]
	return append([]byte(nil), data...), ok
}

func (f *installerFixture) start(t *testing.T) *installerFixture {
	t.Helper()
	if f.server != nil {
		t.Fatal("fixture server already started")
	}
	basePath := "/JITGuard/jitguard-cli/releases"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case basePath + "/latest":
			http.Redirect(w, r, basePath+"/tag/"+f.tag, http.StatusFound)
		case basePath + "/tag/" + f.tag:
			w.WriteHeader(http.StatusOK)
		default:
			prefix := basePath + "/download/" + f.tag + "/"
			if strings.HasPrefix(r.URL.Path, prefix) {
				name := strings.TrimPrefix(r.URL.Path, prefix)
				if data, ok := f.getFile(name); ok {
					w.Header().Set("Content-Type", "application/octet-stream")
					_, _ = w.Write(data)
					return
				}
			}
			http.NotFound(w, r)
		}
	})
	f.server = httptest.NewServer(handler)
	f.baseURL = f.server.URL + basePath
	t.Cleanup(f.server.Close)
	return f
}

func (f *installerFixture) cloneStarted(t *testing.T) *installerFixture {
	t.Helper()
	return f.clone().start(t)
}

func runProcess(t *testing.T, name string, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = installerEnv(env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run %s %v: %v; stderr=%q", name, args, err, stderr.String())
		}
		code = exitErr.ExitCode()
	}
	if ctx.Err() != nil {
		t.Fatalf("run %s %v timed out: %v; stdout=%q stderr=%q", name, args, ctx.Err(), stdout.String(), stderr.String())
	}
	return code, stdout.String(), stderr.String()
}

func scriptPath(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("scripts", name))
	if err != nil {
		t.Fatalf("resolve script path: %v", err)
	}
	return path
}

func installerScriptEnv(baseURL, homeDir, installDir string, extra map[string]string) map[string]string {
	env := map[string]string{
		"HOME":                                 homeDir,
		"SHELL":                                "/bin/bash",
		"XDG_BIN_HOME":                         "",
		"JITGUARD_INSTALL_BASE_URL":            baseURL,
		"JITGUARD_INSTALL_DIR":                 installDir,
		"JITGUARD_INSTALL_VERSION":             "",
		"JITGUARD_VERSION":                     "",
		"JITGUARD_INSTALL_OS":                  "",
		"JITGUARD_INSTALL_ARCH":                "",
		"JITGUARD_INSTALL_SIGNING_FINGERPRINT": "",
		"JITGUARD_INSTALL_NO_PATH_UPDATE":      "1",
	}
	for key, value := range extra {
		env[key] = value
	}
	return env
}

func runBashInstaller(t *testing.T, baseURL, homeDir, installDir string, extra map[string]string, args ...string) (int, string, string) {
	t.Helper()
	script := scriptPath(t, "install.sh")
	return runProcess(t, "bash", installerScriptEnv(baseURL, homeDir, installDir, extra), append([]string{script}, args...)...)
}

func requireBashInstallerTools(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("bash installer targets macOS and Linux; PowerShell installer is exercised on Windows")
	}
	for _, command := range []string{"bash", "curl", "unzip", "gpg"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("%s not available", command)
		}
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		if _, err := exec.LookPath("shasum"); err != nil {
			t.Skip("neither sha256sum nor shasum available")
		}
	}
}

func assertInstalledVersion(t *testing.T, binaryPath, wantVersion string) {
	t.Helper()
	info, err := os.Stat(binaryPath)
	if err != nil {
		t.Fatalf("installed binary missing: %v", err)
	}
	if info.IsDir() {
		t.Fatalf("installed binary %s is a directory", binaryPath)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("installed binary mode = %v, want executable", info.Mode().Perm())
	}
	cmd := exec.CommandContext(t.Context(), binaryPath, "version", "--json")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("installed jitguard version failed: %v\n%s", err, output)
	}
	var body map[string]string
	if err := json.Unmarshal(output, &body); err != nil {
		t.Fatalf("installed version output = %q: %v", output, err)
	}
	if body["version"] != wantVersion {
		t.Fatalf("installed version = %q, want %q", body["version"], wantVersion)
	}
}

func assertNotInstalled(t *testing.T, binaryPath string) {
	t.Helper()
	if _, err := os.Stat(binaryPath); !os.IsNotExist(err) {
		t.Fatalf("binary %s should not exist after failed install (stat err = %v)", binaryPath, err)
	}
}

func assertProfileAddsDir(t *testing.T, homeDir, profileRelative, installDir string) {
	t.Helper()
	profilePath := filepath.Join(homeDir, filepath.FromSlash(profileRelative))
	data, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("read profile %s: %v", profilePath, err)
	}
	if !strings.Contains(string(data), "# Added by jitguard installer") || !strings.Contains(string(data), "export PATH=") {
		t.Fatalf("profile %s does not add jitguard PATH:\n%s", profilePath, data)
	}
	if strings.Contains(profileRelative, "fish") {
		return
	}
	script := fmt.Sprintf(". \"$HOME/%s\"; command -v jitguard", profileRelative)
	env := map[string]string{"HOME": homeDir, "PATH": os.Getenv("PATH")}
	code, stdout, stderr := runProcess(t, "bash", env, "-c", script)
	if code != 0 {
		t.Fatalf("sourcing %s failed: exit=%d stdout=%q stderr=%q", profileRelative, code, stdout, stderr)
	}
	want := filepath.Join(installDir, "jitguard")
	if got := strings.TrimSpace(stdout); got != want {
		t.Fatalf("profile %s resolves jitguard to %q, want %q\nprofile:\n%s", profileRelative, got, want, data)
	}
}

func installerFailureCases() []struct {
	name   string
	mutate func(t *testing.T, f *installerFixture)
	env    func(f *installerFixture) map[string]string
	want   string
} {
	return []struct {
		name   string
		mutate func(t *testing.T, f *installerFixture)
		env    func(f *installerFixture) map[string]string
		want   string
	}{
		{
			name: "tampered archive",
			mutate: func(t *testing.T, f *installerFixture) {
				data, ok := f.getFile(f.archiveFile())
				if !ok {
					t.Fatal("archive fixture missing")
				}
				f.setFile(f.archiveFile(), append(data, 0))
			},
			want: "checksum mismatch",
		},
		{
			name: "tampered checksums",
			mutate: func(t *testing.T, f *installerFixture) {
				data, ok := f.getFile(f.checksumFile())
				if !ok {
					t.Fatal("checksum fixture missing")
				}
				f.setFile(f.checksumFile(), append(data, []byte("tampered\n")...))
			},
			want: "GPG signature verification failed",
		},
		{
			name: "tampered signature",
			mutate: func(t *testing.T, f *installerFixture) {
				data, ok := f.getFile(f.signatureFile())
				if !ok || len(data) < 4 {
					t.Fatal("signature fixture missing")
				}
				f.setFile(f.signatureFile(), data[:len(data)-4])
			},
			want: "GPG signature verification failed",
		},
		{
			name: "wrong pinned signing fingerprint",
			env: func(f *installerFixture) map[string]string {
				return map[string]string{"JITGUARD_INSTALL_SIGNING_FINGERPRINT": strings.Repeat("A", 40)}
			},
			want: "fingerprint mismatch",
		},
		{
			name: "missing public key asset",
			mutate: func(t *testing.T, f *installerFixture) {
				f.removeFile(f.publicKeyFile())
			},
			want: "failed to download",
		},
		{
			name: "missing checksum entry",
			mutate: func(t *testing.T, f *installerFixture) {
				data, ok := f.getFile(f.checksumFile())
				if !ok {
					t.Fatal("checksum fixture missing")
				}
				kept := []string{}
				for _, line := range strings.Split(string(data), "\n") {
					if strings.TrimSpace(line) == "" || strings.Contains(line, "  "+f.archiveFile()) {
						continue
					}
					kept = append(kept, line)
				}
				f.setChecksumsAndSign(t, []byte(strings.Join(kept, "\n")+"\n"))
			},
			want: "checksum entry",
		},
	}
}

func TestInstallerBashInstallsVerifiedRelease(t *testing.T) {
	requireBashInstallerTools(t)
	f := newInstallerFixture(t).start(t)
	installDir := filepath.Join(t.TempDir(), "bin")
	code, stdout, stderr := runBashInstaller(t, f.baseURL, t.TempDir(), installDir, nil)
	if code != 0 {
		t.Fatalf("install.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertInstalledVersion(t, filepath.Join(installDir, "jitguard"), f.version)
	if !strings.Contains(stdout, "Installed jitguard "+f.version) {
		t.Fatalf("stdout = %q, want installed message", stdout)
	}
}

func TestInstallerBashSupportsVersionAndDirFlags(t *testing.T) {
	requireBashInstallerTools(t)
	f := newInstallerFixture(t).start(t)
	installDir := filepath.Join(t.TempDir(), "custom-bin")
	homeDir := t.TempDir()
	code, stdout, stderr := runBashInstaller(t, f.baseURL, homeDir, "", nil, "--version", "v"+f.version, "--dir", installDir)
	if code != 0 {
		t.Fatalf("install.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertInstalledVersion(t, filepath.Join(installDir, "jitguard"), f.version)
}

func TestInstallerBashUpdatesBashProfilePath(t *testing.T) {
	requireBashInstallerTools(t)
	f := newInstallerFixture(t).start(t)
	homeDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "bin")
	env := map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0", "SHELL": "/bin/bash"}
	code, stdout, stderr := runBashInstaller(t, f.baseURL, homeDir, installDir, env)
	if code != 0 {
		t.Fatalf("install.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertProfileAddsDir(t, homeDir, ".profile", installDir)
	if !strings.Contains(stderr, "~/.profile") {
		t.Fatalf("stderr = %q, want accurate profile message mentioning ~/.profile", stderr)
	}
}

func TestInstallerBashCreatesZshProfileOnFreshHome(t *testing.T) {
	requireBashInstallerTools(t)
	f := newInstallerFixture(t).start(t)
	homeDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "bin")
	env := map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0", "SHELL": "/bin/zsh"}
	code, stdout, stderr := runBashInstaller(t, f.baseURL, homeDir, installDir, env)
	if code != 0 {
		t.Fatalf("install.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertProfileAddsDir(t, homeDir, ".zprofile", installDir)
	for _, absent := range []string{".profile", ".zshrc"} {
		if _, err := os.Stat(filepath.Join(homeDir, absent)); !os.IsNotExist(err) {
			t.Fatalf("fresh zsh home unexpectedly created %s (stat err = %v)", absent, err)
		}
	}
	if !strings.Contains(stderr, "~/.zprofile") || strings.Contains(stderr, "~/.profile") {
		t.Fatalf("stderr = %q, want accurate message mentioning only ~/.zprofile", stderr)
	}
}

func TestInstallerBashQuotesInstallDirWithSpaceAndQuote(t *testing.T) {
	requireBashInstallerTools(t)
	f := newInstallerFixture(t).start(t)
	homeDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "bin with space's")
	env := map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0", "SHELL": "/bin/bash"}
	code, stdout, stderr := runBashInstaller(t, f.baseURL, homeDir, installDir, env)
	if code != 0 {
		t.Fatalf("install.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertInstalledVersion(t, filepath.Join(installDir, "jitguard"), f.version)
	assertProfileAddsDir(t, homeDir, ".profile", installDir)
}

func TestInstallerBashNoPathUpdateLeavesProfilesUntouched(t *testing.T) {
	requireBashInstallerTools(t)
	f := newInstallerFixture(t).start(t)
	homeDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "bin")
	env := map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "1"}
	code, stdout, stderr := runBashInstaller(t, f.baseURL, homeDir, installDir, env)
	if code != 0 {
		t.Fatalf("install.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(homeDir, ".profile")); !os.IsNotExist(err) {
		t.Fatalf("installer wrote .profile despite JITGUARD_INSTALL_NO_PATH_UPDATE=1 (stat err = %v)", err)
	}
	if !strings.Contains(stderr, "not on your PATH") || !strings.Contains(stderr, "export PATH=") {
		t.Fatalf("stderr = %q, want PATH note with export snippet", stderr)
	}
}

func TestInstallerBashRejectsUnsafeInstallDir(t *testing.T) {
	requireBashInstallerTools(t)
	cases := map[string]string{
		"double quote": `bin"quote`,
		"dollar":       "bin$HOME",
		"backtick":     "bin`id`",
		"newline":      "bin\nline",
		"star":         "bin*glob",
		"question":     "bin?glob",
		"bracket":      "bin[abc]",
		"colon":        "bin:path",
		"semicolon":    "bin;path",
	}
	for name, suffix := range cases {
		t.Run(name, func(t *testing.T) {
			homeDir := t.TempDir()
			installDir := filepath.Join(t.TempDir(), suffix)
			code, stdout, stderr := runBashInstaller(t, "http://127.0.0.1:9", homeDir, installDir, nil)
			if code == 0 {
				t.Fatalf("install.sh succeeded for unsafe dir %q; stdout=%q stderr=%q", installDir, stdout, stderr)
			}
			if !strings.Contains(stderr, "invalid installation directory") {
				t.Fatalf("stderr = %q, want invalid installation directory", stderr)
			}
			assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
		})
	}
}

func TestInstallerBashFailsClosedOnVerificationErrors(t *testing.T) {
	requireBashInstallerTools(t)
	base := newInstallerFixture(t)
	for _, tc := range installerFailureCases() {
		t.Run(tc.name, func(t *testing.T) {
			f := base.cloneStarted(t)
			if tc.mutate != nil {
				tc.mutate(t, f)
			}
			installDir := filepath.Join(t.TempDir(), "bin")
			extra := map[string]string{"JITGUARD_INSTALL_VERSION": f.tag}
			if tc.env != nil {
				for key, value := range tc.env(f) {
					extra[key] = value
				}
			}
			code, stdout, stderr := runBashInstaller(t, f.baseURL, t.TempDir(), installDir, extra)
			if code == 0 {
				t.Fatalf("install.sh succeeded, want failure; stdout=%q stderr=%q", stdout, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr = %q, want containing %q", stderr, tc.want)
			}
			assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
		})
	}
}

func TestInstallerBashRejectsUnsupportedPlatform(t *testing.T) {
	requireBashInstallerTools(t)
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "os", env: map[string]string{"JITGUARD_INSTALL_OS": "plan9"}, want: "unsupported operating system"},
		{name: "architecture", env: map[string]string{"JITGUARD_INSTALL_OS": "Linux", "JITGUARD_INSTALL_ARCH": "riscv64"}, want: "unsupported architecture"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installDir := filepath.Join(t.TempDir(), "bin")
			code, stdout, stderr := runBashInstaller(t, "http://127.0.0.1:9", t.TempDir(), installDir, tc.env)
			if code == 0 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit=%d stderr=%q, want failure containing %q (stdout=%q)", code, stderr, tc.want, stdout)
			}
			assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
		})
	}
}

func TestInstallerBashRejectsInvalidVersion(t *testing.T) {
	requireBashInstallerTools(t)
	installDir := filepath.Join(t.TempDir(), "bin")
	env := map[string]string{"JITGUARD_INSTALL_VERSION": "../escape"}
	code, stdout, stderr := runBashInstaller(t, "http://127.0.0.1:9", t.TempDir(), installDir, env)
	if code == 0 || !strings.Contains(stderr, "invalid release version") {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want invalid version failure", code, stdout, stderr)
	}
	assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
}

func TestInstallerBashInFreshContainer(t *testing.T) {
	if os.Getenv("JITGUARD_TEST_INSTALLER_CONTAINER") != "1" {
		t.Skip("set JITGUARD_TEST_INSTALLER_CONTAINER=1 in a Docker-enabled job to install in a fresh container")
	}
	if runtime.GOOS != "linux" {
		t.Skip("fresh container verification runs on Linux")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not available")
	}
	f := newInstallerFixture(t).start(t)
	script := scriptPath(t, "install.sh")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--network", "host",
		"--volume", script+":/install.sh:ro",
		"--env", "JITGUARD_INSTALL_BASE_URL="+f.baseURL,
		"--env", "JITGUARD_INSTALL_NO_PATH_UPDATE=1",
		"--env", "JITGUARD_INSTALL_VERSION="+f.tag,
		installerContainerImage,
		"bash", "-euxo", "pipefail", "-c",
		"apt-get update -qq && apt-get install -y -qq --no-install-recommends ca-certificates curl gnupg unzip >/dev/null && bash /install.sh --dir /tmp/jitguard-bin >&2 && /tmp/jitguard-bin/jitguard version --json",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("fresh container install timed out: %v\nstdout=%q\nstderr=%s", ctx.Err(), stdout.String(), stderr.String())
	}
	if err != nil {
		t.Fatalf("fresh container install failed: %v\nstdout=%q\nstderr=%s", err, stdout.String(), stderr.String())
	}
	var body map[string]string
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &body); err != nil {
		t.Fatalf("fresh container version output = %q: %v\nstderr=%s", stdout.String(), err, stderr.String())
	}
	if body["version"] != f.version {
		t.Fatalf("fresh container version = %q, want %q", body["version"], f.version)
	}
}

func lookupPowerShell(t *testing.T) string {
	t.Helper()
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		return pwsh
	}
	if runtime.GOOS == "windows" {
		if powershell, err := exec.LookPath("powershell"); err == nil {
			return powershell
		}
	}
	t.Skip("PowerShell not available")
	return ""
}

func requireGPGBinary(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not available")
	}
}

func runPowerShellInstaller(t *testing.T, pwsh, baseURL, homeDir, installDir string, extraArgs []string, extraEnv map[string]string) (int, string, string) {
	t.Helper()
	script := scriptPath(t, "install.ps1")
	args := []string{"-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script,
		"-BaseUrl", baseURL, "-InstallDir", installDir}
	args = append(args, extraArgs...)
	return runProcess(t, pwsh, installerScriptEnv(baseURL, homeDir, installDir, extraEnv), args...)
}

func TestInstallerPowerShellInstallsVerifiedRelease(t *testing.T) {
	pwsh := lookupPowerShell(t)
	f := newInstallerFixture(t).start(t)
	installDir := filepath.Join(t.TempDir(), "bin")
	code, stdout, stderr := runPowerShellInstaller(t, pwsh, f.baseURL, t.TempDir(), installDir, []string{"-NoPathUpdate"}, nil)
	if code != 0 {
		t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertInstalledVersion(t, filepath.Join(installDir, f.binaryName()), f.version)
	if !strings.Contains(stdout, "Installed jitguard "+f.version) {
		t.Fatalf("stdout = %q, want installed message", stdout)
	}
}

func TestInstallerPowerShellSupportsVersionFlag(t *testing.T) {
	pwsh := lookupPowerShell(t)
	f := newInstallerFixture(t).start(t)
	installDir := filepath.Join(t.TempDir(), "custom-bin")
	code, stdout, stderr := runPowerShellInstaller(t, pwsh, f.baseURL, t.TempDir(), installDir, []string{"-Version", "v" + f.version, "-NoPathUpdate"}, nil)
	if code != 0 {
		t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertInstalledVersion(t, filepath.Join(installDir, f.binaryName()), f.version)
}

func TestInstallerPowerShellUpdatesUnixProfilePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows PATH updates are covered by the registry test")
	}
	pwsh := lookupPowerShell(t)
	f := newInstallerFixture(t).start(t)
	homeDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "bin")
	env := map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0", "SHELL": "/bin/bash"}
	code, stdout, stderr := runPowerShellInstaller(t, pwsh, f.baseURL, homeDir, installDir, nil, env)
	if code != 0 {
		t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertProfileAddsDir(t, homeDir, ".profile", installDir)
	if !strings.Contains(stdout, "~/.profile") {
		t.Fatalf("stdout = %q, want accurate profile message mentioning ~/.profile", stdout)
	}
}

func TestInstallerPowerShellCreatesZshProfileOnFreshHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("zsh profile handling applies to Unix")
	}
	pwsh := lookupPowerShell(t)
	f := newInstallerFixture(t).start(t)
	homeDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "bin")
	env := map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0", "SHELL": "/bin/zsh"}
	code, stdout, stderr := runPowerShellInstaller(t, pwsh, f.baseURL, homeDir, installDir, nil, env)
	if code != 0 {
		t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertProfileAddsDir(t, homeDir, ".zprofile", installDir)
	for _, absent := range []string{".profile", ".zshrc"} {
		if _, err := os.Stat(filepath.Join(homeDir, absent)); !os.IsNotExist(err) {
			t.Fatalf("fresh zsh home unexpectedly created %s (stat err = %v)", absent, err)
		}
	}
	if !strings.Contains(stdout, "~/.zprofile") || strings.Contains(stdout, "~/.profile") {
		t.Fatalf("stdout = %q, want accurate message mentioning only ~/.zprofile", stdout)
	}
}

func TestInstallerPowerShellQuotesInstallDirWithSpaceAndQuote(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell profile quoting applies to Unix")
	}
	pwsh := lookupPowerShell(t)
	f := newInstallerFixture(t).start(t)
	homeDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "bin with space's")
	env := map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0", "SHELL": "/bin/bash"}
	code, stdout, stderr := runPowerShellInstaller(t, pwsh, f.baseURL, homeDir, installDir, nil, env)
	if code != 0 {
		t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertInstalledVersion(t, filepath.Join(installDir, f.binaryName()), f.version)
	assertProfileAddsDir(t, homeDir, ".profile", installDir)
}

func TestInstallerPowerShellNoPathUpdateLeavesProfilesUntouched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows -NoPathUpdate is covered by install tests")
	}
	pwsh := lookupPowerShell(t)
	f := newInstallerFixture(t).start(t)
	homeDir := t.TempDir()
	installDir := filepath.Join(t.TempDir(), "bin")
	code, stdout, stderr := runPowerShellInstaller(t, pwsh, f.baseURL, homeDir, installDir, []string{"-NoPathUpdate"}, nil)
	if code != 0 {
		t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(homeDir, ".profile")); !os.IsNotExist(err) {
		t.Fatalf("installer wrote .profile despite -NoPathUpdate (stat err = %v)", err)
	}
	if !strings.Contains(stdout, "not on your PATH") || !strings.Contains(stdout, "export PATH=") {
		t.Fatalf("stdout = %q, want PATH note with export snippet", stdout)
	}
}

func TestInstallerPowerShellRejectsUnsafeInstallDir(t *testing.T) {
	pwsh := lookupPowerShell(t)
	requireGPGBinary(t)
	cases := map[string]string{
		"double quote": `bin"quote`,
		"newline":      "bin\nline",
		"star":         "bin*glob",
		"semicolon":    "bin;path",
	}
	if runtime.GOOS == "windows" {
		cases["percent"] = "bin%TEMP%"
		cases["pipe"] = "bin|pipe"
	} else {
		cases["dollar"] = "bin$HOME"
		cases["backtick"] = "bin`id`"
		cases["colon"] = "bin:path"
	}
	for name, suffix := range cases {
		t.Run(name, func(t *testing.T) {
			homeDir := t.TempDir()
			installDir := filepath.Join(t.TempDir(), suffix)
			code, stdout, stderr := runPowerShellInstaller(t, pwsh, "http://127.0.0.1:9", homeDir, installDir, []string{"-NoPathUpdate"}, nil)
			if code == 0 {
				t.Fatalf("install.ps1 succeeded for unsafe dir %q; stdout=%q stderr=%q", installDir, stdout, stderr)
			}
			if !strings.Contains(stderr, "invalid installation directory") {
				t.Fatalf("stderr = %q, want invalid installation directory", stderr)
			}
			assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
		})
	}
}

func TestInstallerPowerShellFailsClosedOnVerificationErrors(t *testing.T) {
	pwsh := lookupPowerShell(t)
	base := newInstallerFixture(t)
	for _, tc := range installerFailureCases() {
		t.Run(tc.name, func(t *testing.T) {
			f := base.cloneStarted(t)
			if tc.mutate != nil {
				tc.mutate(t, f)
			}
			installDir := filepath.Join(t.TempDir(), "bin")
			extra := map[string]string{"JITGUARD_INSTALL_VERSION": f.tag}
			if tc.env != nil {
				for key, value := range tc.env(f) {
					extra[key] = value
				}
			}
			code, stdout, stderr := runPowerShellInstaller(t, pwsh, f.baseURL, t.TempDir(), installDir, []string{"-Version", f.tag, "-NoPathUpdate"}, extra)
			if code == 0 {
				t.Fatalf("install.ps1 succeeded, want failure; stdout=%q stderr=%q", stdout, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr = %q, want containing %q", stderr, tc.want)
			}
			assertNotInstalled(t, filepath.Join(installDir, f.binaryName()))
		})
	}
}

func TestInstallerPowerShellRejectsUnsupportedPlatform(t *testing.T) {
	pwsh := lookupPowerShell(t)
	requireGPGBinary(t)
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "os", env: map[string]string{"JITGUARD_INSTALL_OS": "plan9"}, want: "unsupported operating system"},
		{name: "architecture", env: map[string]string{"JITGUARD_INSTALL_OS": "Linux", "JITGUARD_INSTALL_ARCH": "riscv64"}, want: "unsupported architecture"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installDir := filepath.Join(t.TempDir(), "bin")
			code, stdout, stderr := runPowerShellInstaller(t, pwsh, "http://127.0.0.1:9", t.TempDir(), installDir, []string{"-NoPathUpdate"}, tc.env)
			if code == 0 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit=%d stderr=%q, want failure containing %q (stdout=%q)", code, stderr, tc.want, stdout)
			}
			assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
		})
	}
}

func TestInstallerPowerShellRejectsInvalidVersion(t *testing.T) {
	pwsh := lookupPowerShell(t)
	requireGPGBinary(t)
	installDir := filepath.Join(t.TempDir(), "bin")
	code, stdout, stderr := runPowerShellInstaller(t, pwsh, "http://127.0.0.1:9", t.TempDir(), installDir, []string{"-Version", "../escape", "-NoPathUpdate"}, nil)
	if code == 0 || !strings.Contains(stderr, "invalid release version") {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want invalid version failure", code, stdout, stderr)
	}
	assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
}

type userPathRegistration struct {
	Exists bool
	Value  *string
	Kind   string
}

func runPowerShellScript(t *testing.T, pwsh, script string, env map[string]string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, pwsh, "-NoLogo", "-NoProfile", "-Command", script)
	cmd.Env = installerEnv(env)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("pwsh script failed: %v\n%s", err, output)
	}
	return strings.TrimSpace(string(output))
}

func readUserPathRegistration(t *testing.T, pwsh string) userPathRegistration {
	t.Helper()
	script := `$key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $false)
if ($null -eq $key) { '{"exists":false}'; exit 0 }
try {
  $value = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
  $kind = $null
  if ($null -ne $value) { $kind = $key.GetValueKind('Path').ToString() }
  [pscustomobject]@{ exists = $true; value = $value; kind = $kind } | ConvertTo-Json -Compress
} finally { $key.Close() }`
	output := runPowerShellScript(t, pwsh, script, nil)
	var raw struct {
		Exists bool    `json:"exists"`
		Value  *string `json:"value"`
		Kind   *string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(output), &raw); err != nil {
		t.Fatalf("decode user PATH registration %q: %v", output, err)
	}
	kind := ""
	if raw.Kind != nil {
		kind = *raw.Kind
	}
	return userPathRegistration{Exists: raw.Exists, Value: raw.Value, Kind: kind}
}

func writeUserPathRegistration(t *testing.T, pwsh string, registration userPathRegistration) {
	t.Helper()
	script := `$key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
try {
  if ($env:JITGUARD_TEST_PATH_NULL -eq '1') {
    $key.DeleteValue('Path', $false)
  } else {
    $key.SetValue('Path', $env:JITGUARD_TEST_PATH_VALUE, [Microsoft.Win32.RegistryValueKind]$env:JITGUARD_TEST_PATH_KIND)
  }
} finally { $key.Close() }`
	env := map[string]string{
		"JITGUARD_TEST_PATH_NULL":  "0",
		"JITGUARD_TEST_PATH_VALUE": "",
		"JITGUARD_TEST_PATH_KIND":  registration.Kind,
	}
	if !registration.Exists || registration.Value == nil {
		env["JITGUARD_TEST_PATH_NULL"] = "1"
	} else {
		env["JITGUARD_TEST_PATH_VALUE"] = *registration.Value
	}
	runPowerShellScript(t, pwsh, script, env)
}

func TestInstallerPowerShellPreservesWindowsUserPathRegistryKind(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows user PATH registry value kind applies to Windows")
	}
	pwsh := lookupPowerShell(t)
	f := newInstallerFixture(t).start(t)
	original := readUserPathRegistration(t, pwsh)
	t.Cleanup(func() {
		writeUserPathRegistration(t, pwsh, original)
	})
	seedRaw := `%USERPROFILE%\jitguard-test-bin;%LOCALAPPDATA%\Microsoft\WindowsApps`
	writeUserPathRegistration(t, pwsh, userPathRegistration{Exists: true, Value: &seedRaw, Kind: "ExpandString"})

	installDir := filepath.Join(t.TempDir(), "bin")
	code, stdout, stderr := runPowerShellInstaller(t, pwsh, f.baseURL, t.TempDir(), installDir, []string{"-Version", f.tag}, map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0"})
	if code != 0 {
		t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	assertInstalledVersion(t, filepath.Join(installDir, f.binaryName()), f.version)
	updated := readUserPathRegistration(t, pwsh)
	if !updated.Exists || updated.Value == nil {
		t.Fatalf("user PATH registration missing after install")
	}
	if updated.Kind != "ExpandString" {
		t.Fatalf("user PATH kind = %q, want ExpandString", updated.Kind)
	}
	if !strings.Contains(*updated.Value, `%USERPROFILE%\jitguard-test-bin`) {
		t.Fatalf("user PATH lost REG_EXPAND_SZ token: %q", *updated.Value)
	}
	if !containsPathEntry(*updated.Value, installDir, ";") {
		t.Fatalf("user PATH %q does not contain %s", *updated.Value, installDir)
	}
}

func containsPathEntry(pathValue, dir, separator string) bool {
	for _, entry := range strings.Split(pathValue, separator) {
		if strings.EqualFold(strings.TrimRight(entry, `\/`), strings.TrimRight(dir, `\/`)) {
			return true
		}
	}
	return false
}
