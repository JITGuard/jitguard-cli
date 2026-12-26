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
)

const (
	installerFixtureVersion    = "1.2.3"
	installerFixtureTag        = "v1.2.3"
	installerFixturePassphrase = "test-passphrase"
	installerPublicKeyFile     = "jitguard-cli-signing-key.asc"
)

type installerFixture struct {
	t             *testing.T
	version       string
	tag           string
	osName        string
	arch          string
	archiveFile   string
	checksumFile  string
	signatureFile string
	gnupgHome     string
	fingerprint   string
	files         map[string][]byte
	mu            sync.Mutex
	server        *httptest.Server
	baseURL       string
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
		"--quick-generate-key", "JITGuard Test Signing <test@jitguard.local>", "rsa2048", "sign", "1d",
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

	fixture := &installerFixture{
		t:             t,
		version:       installerFixtureVersion,
		tag:           installerFixtureTag,
		osName:        runtime.GOOS,
		arch:          runtime.GOARCH,
		archiveFile:   fmt.Sprintf("jitguard_%s_%s_%s.zip", installerFixtureVersion, runtime.GOOS, runtime.GOARCH),
		checksumFile:  fmt.Sprintf("jitguard_%s_SHA256SUMS", installerFixtureVersion),
		signatureFile: fmt.Sprintf("jitguard_%s_SHA256SUMS.sig", installerFixtureVersion),
		gnupgHome:     gnupgHome,
		fingerprint:   fingerprint,
		files:         map[string][]byte{},
	}
	binaryName := "jitguard"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binary := buildFixtureBinary(t, runtime.GOOS, runtime.GOARCH, installerFixtureVersion)
	archive := zipReleaseFixture(t, binaryName, binary)
	digest := sha256.Sum256(archive)
	checksums := fmt.Sprintf("%s  %s\n%s  jitguard_%s_freebsd_amd64.zip\n",
		hex.EncodeToString(digest[:]), fixture.archiveFile, strings.Repeat("0", 64), fixture.version)
	fixture.files[fixture.archiveFile] = archive
	fixture.files[installerPublicKeyFile] = publicKey
	fixture.setChecksumsAndSign(t, []byte(checksums))
	return fixture
}

func (f *installerFixture) clone() *installerFixture {
	copyFixture := &installerFixture{
		t:             f.t,
		version:       f.version,
		tag:           f.tag,
		osName:        f.osName,
		arch:          f.arch,
		archiveFile:   f.archiveFile,
		checksumFile:  f.checksumFile,
		signatureFile: f.signatureFile,
		gnupgHome:     f.gnupgHome,
		fingerprint:   f.fingerprint,
		files:         make(map[string][]byte, len(f.files)),
	}
	for name, data := range f.files {
		copyFixture.files[name] = append([]byte(nil), data...)
	}
	return copyFixture
}

func (f *installerFixture) setChecksumsAndSign(t *testing.T, content []byte) {
	t.Helper()
	tempDir := t.TempDir()
	checksumPath := filepath.Join(tempDir, f.checksumFile)
	if err := os.WriteFile(checksumPath, content, 0o600); err != nil {
		t.Fatalf("write checksum fixture: %v", err)
	}
	signaturePath := filepath.Join(tempDir, f.signatureFile)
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
	f.files[f.checksumFile] = append([]byte(nil), content...)
	f.files[f.signatureFile] = signature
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

func (f *installerFixture) start(t *testing.T) {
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

type installerFailureCase struct {
	name   string
	mutate func(t *testing.T, f *installerFixture)
	env    func(f *installerFixture) map[string]string
	want   string
}

func installerFailureCases() []installerFailureCase {
	return []installerFailureCase{
		{
			name: "tampered archive",
			mutate: func(t *testing.T, f *installerFixture) {
				data, ok := f.getFile(f.archiveFile)
				if !ok {
					t.Fatal("archive fixture missing")
				}
				f.setFile(f.archiveFile, append(data, 0))
			},
			want: "checksum mismatch",
		},
		{
			name: "tampered checksums",
			mutate: func(t *testing.T, f *installerFixture) {
				data, ok := f.getFile(f.checksumFile)
				if !ok {
					t.Fatal("checksum fixture missing")
				}
				f.setFile(f.checksumFile, append(data, []byte("tampered\n")...))
			},
			want: "GPG signature verification failed",
		},
		{
			name: "tampered signature",
			mutate: func(t *testing.T, f *installerFixture) {
				data, ok := f.getFile(f.signatureFile)
				if !ok || len(data) < 4 {
					t.Fatal("signature fixture missing")
				}
				f.setFile(f.signatureFile, data[:len(data)-4])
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
				f.removeFile(installerPublicKeyFile)
			},
			want: "failed to download",
		},
		{
			name: "missing checksum entry",
			mutate: func(t *testing.T, f *installerFixture) {
				data, ok := f.getFile(f.checksumFile)
				if !ok {
					t.Fatal("checksum fixture missing")
				}
				kept := []string{}
				for _, line := range strings.Split(string(data), "\n") {
					if strings.TrimSpace(line) == "" || strings.Contains(line, "  "+f.archiveFile) {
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

func TestInstallerBash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash installer targets macOS and Linux; PowerShell installer is exercised on Windows")
	}
	for _, command := range []string{"bash", "curl", "unzip", "gpg"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("%s not available", command)
		}
	}
	base := newInstallerFixture(t)
	script := scriptPath(t, "install.sh")

	bashEnv := func(f *installerFixture, installDir, homeDir string, extra map[string]string) map[string]string {
		env := map[string]string{
			"HOME":                            homeDir,
			"JITGUARD_INSTALL_BASE_URL":       f.baseURL,
			"JITGUARD_INSTALL_DIR":            installDir,
			"JITGUARD_INSTALL_VERSION":        "",
			"JITGUARD_INSTALL_NO_PATH_UPDATE": "1",
		}
		for key, value := range extra {
			env[key] = value
		}
		return env
	}

	t.Run("installs latest verified release and updates profile PATH", func(t *testing.T) {
		f := base.clone()
		f.start(t)
		installDir := filepath.Join(t.TempDir(), "bin")
		homeDir := t.TempDir()
		env := bashEnv(f, installDir, homeDir, map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0"})
		code, stdout, stderr := runProcess(t, "bash", env, script)
		if code != 0 {
			t.Fatalf("install.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
		}
		assertInstalledVersion(t, filepath.Join(installDir, "jitguard"), f.version)
		if !strings.Contains(stdout, "Installed jitguard 1.2.3") {
			t.Fatalf("stdout = %q, want installed message", stdout)
		}
		profile, err := os.ReadFile(filepath.Join(homeDir, ".profile"))
		if err != nil {
			t.Fatalf("read profile: %v", err)
		}
		if !strings.Contains(string(profile), "export PATH=\""+installDir+":$PATH\"") {
			t.Fatalf("profile does not add %s to PATH:\n%s", installDir, profile)
		}
	})

	t.Run("supports --version and --dir flags", func(t *testing.T) {
		f := base.clone()
		f.start(t)
		installDir := filepath.Join(t.TempDir(), "custom-bin")
		homeDir := t.TempDir()
		env := bashEnv(f, "", homeDir, map[string]string{"JITGUARD_INSTALL_DIR": ""})
		code, stdout, stderr := runProcess(t, "bash", env, script, "--version", "v1.2.3", "--dir", installDir)
		if code != 0 {
			t.Fatalf("install.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
		}
		assertInstalledVersion(t, filepath.Join(installDir, "jitguard"), "1.2.3")
	})

	t.Run("fails closed on verification errors", func(t *testing.T) {
		for _, tc := range installerFailureCases() {
			t.Run(tc.name, func(t *testing.T) {
				f := base.clone()
				if tc.mutate != nil {
					tc.mutate(t, f)
				}
				f.start(t)
				installDir := filepath.Join(t.TempDir(), "bin")
				extra := map[string]string{"JITGUARD_INSTALL_VERSION": f.tag}
				if tc.env != nil {
					for key, value := range tc.env(f) {
						extra[key] = value
					}
				}
				env := bashEnv(f, installDir, t.TempDir(), extra)
				code, stdout, stderr := runProcess(t, "bash", env, script)
				if code == 0 {
					t.Fatalf("install.sh succeeded, want failure; stdout=%q stderr=%q", stdout, stderr)
				}
				if !strings.Contains(stderr, tc.want) {
					t.Fatalf("stderr = %q, want containing %q", stderr, tc.want)
				}
				assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
			})
		}
	})

	t.Run("rejects unsupported OS and architecture", func(t *testing.T) {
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
				f := base.clone()
				f.start(t)
				installDir := filepath.Join(t.TempDir(), "bin")
				extra := map[string]string{"JITGUARD_INSTALL_VERSION": f.tag}
				for key, value := range tc.env {
					extra[key] = value
				}
				env := bashEnv(f, installDir, t.TempDir(), extra)
				code, stdout, stderr := runProcess(t, "bash", env, script)
				if code == 0 || !strings.Contains(stderr, tc.want) {
					t.Fatalf("exit=%d stderr=%q, want failure containing %q (stdout=%q)", code, stderr, tc.want, stdout)
				}
				assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
			})
		}
	})

	t.Run("rejects invalid version", func(t *testing.T) {
		f := base.clone()
		f.start(t)
		installDir := filepath.Join(t.TempDir(), "bin")
		env := bashEnv(f, installDir, t.TempDir(), map[string]string{"JITGUARD_INSTALL_VERSION": "../escape"})
		code, stdout, stderr := runProcess(t, "bash", env, script)
		if code == 0 || !strings.Contains(stderr, "invalid release version") {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want invalid version failure", code, stdout, stderr)
		}
		assertNotInstalled(t, filepath.Join(installDir, "jitguard"))
	})
}

func TestInstallerPowerShell(t *testing.T) {
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not available")
	}
	pwsh, err := exec.LookPath("pwsh")
	if err != nil && runtime.GOOS == "windows" {
		pwsh, err = exec.LookPath("powershell")
	}
	if err != nil {
		t.Skip("PowerShell not available")
	}
	base := newInstallerFixture(t)
	script := scriptPath(t, "install.ps1")

	binaryName := "jitguard"
	if runtime.GOOS == "windows" {
		binaryName = "jitguard.exe"
	}

	psEnv := func(f *installerFixture, installDir, homeDir string, extra map[string]string) map[string]string {
		env := map[string]string{
			"HOME":                            homeDir,
			"JITGUARD_INSTALL_BASE_URL":       f.baseURL,
			"JITGUARD_INSTALL_DIR":            installDir,
			"JITGUARD_INSTALL_VERSION":        "",
			"JITGUARD_INSTALL_NO_PATH_UPDATE": "1",
		}
		for key, value := range extra {
			env[key] = value
		}
		return env
	}
	psInstall := func(t *testing.T, f *installerFixture, installDir, homeDir string, extraArgs []string, extraEnv map[string]string) (int, string, string) {
		t.Helper()
		f.start(t)
		args := []string{"-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script,
			"-BaseUrl", f.baseURL, "-InstallDir", installDir}
		args = append(args, extraArgs...)
		return runProcess(t, pwsh, psEnv(f, installDir, homeDir, extraEnv), args...)
	}

	t.Run("installs latest verified release", func(t *testing.T) {
		f := base.clone()
		installDir := filepath.Join(t.TempDir(), "bin")
		homeDir := t.TempDir()
		code, stdout, stderr := psInstall(t, f, installDir, homeDir, []string{"-NoPathUpdate"}, nil)
		if code != 0 {
			t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
		}
		assertInstalledVersion(t, filepath.Join(installDir, binaryName), f.version)
	})

	t.Run("supports explicit version and updates PATH", func(t *testing.T) {
		f := base.clone()
		installDir := filepath.Join(t.TempDir(), "custom-bin")
		homeDir := t.TempDir()
		extraArgs := []string{"-Version", "v1.2.3"}
		extraEnv := map[string]string{"JITGUARD_INSTALL_NO_PATH_UPDATE": "0"}
		if runtime.GOOS == "windows" {
			original := getUserPath(t, pwsh)
			t.Cleanup(func() { restoreUserPath(t, pwsh, original) })
			code, stdout, stderr := psInstall(t, f, installDir, homeDir, extraArgs, extraEnv)
			if code != 0 {
				t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
			}
			assertInstalledVersion(t, filepath.Join(installDir, binaryName), "1.2.3")
			updated := getUserPath(t, pwsh)
			if updated == nil || !containsPathEntry(*updated, installDir, ";") {
				t.Fatalf("user PATH %v does not contain %s", updated, installDir)
			}
		} else {
			code, stdout, stderr := psInstall(t, f, installDir, homeDir, extraArgs, extraEnv)
			if code != 0 {
				t.Fatalf("install.ps1 exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
			}
			assertInstalledVersion(t, filepath.Join(installDir, binaryName), "1.2.3")
			profile, err := os.ReadFile(filepath.Join(homeDir, ".profile"))
			if err != nil {
				t.Fatalf("read profile: %v", err)
			}
			if !strings.Contains(string(profile), "export PATH=\""+installDir+":$PATH\"") {
				t.Fatalf("profile does not add %s to PATH:\n%s", installDir, profile)
			}
		}
	})

	t.Run("fails closed on verification errors", func(t *testing.T) {
		for _, tc := range installerFailureCases() {
			t.Run(tc.name, func(t *testing.T) {
				f := base.clone()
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
				code, stdout, stderr := psInstall(t, f, installDir, t.TempDir(), []string{"-Version", f.tag, "-NoPathUpdate"}, extra)
				if code == 0 {
					t.Fatalf("install.ps1 succeeded, want failure; stdout=%q stderr=%q", stdout, stderr)
				}
				if !strings.Contains(stderr, tc.want) {
					t.Fatalf("stderr = %q, want containing %q", stderr, tc.want)
				}
				assertNotInstalled(t, filepath.Join(installDir, binaryName))
			})
		}
	})

	t.Run("rejects unsupported OS and architecture", func(t *testing.T) {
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
				f := base.clone()
				installDir := filepath.Join(t.TempDir(), "bin")
				code, stdout, stderr := psInstall(t, f, installDir, t.TempDir(), []string{"-Version", f.tag, "-NoPathUpdate"}, tc.env)
				if code == 0 || !strings.Contains(stderr, tc.want) {
					t.Fatalf("exit=%d stderr=%q, want failure containing %q (stdout=%q)", code, stderr, tc.want, stdout)
				}
				assertNotInstalled(t, filepath.Join(installDir, binaryName))
			})
		}
	})
}

func containsPathEntry(pathValue, dir, separator string) bool {
	for _, entry := range strings.Split(pathValue, separator) {
		if strings.EqualFold(strings.TrimRight(entry, `\/`), strings.TrimRight(dir, `\/`)) {
			return true
		}
	}
	return false
}

func getUserPath(t *testing.T, pwsh string) *string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoLogo", "-NoProfile", "-Command", "[Environment]::GetEnvironmentVariable('Path','User') | ConvertTo-Json -Compress")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("get user PATH: %v\n%s", err, output)
	}
	var value *string
	if err := json.Unmarshal(bytes.TrimSpace(output), &value); err != nil {
		t.Fatalf("decode user PATH %q: %v", output, err)
	}
	return value
}

func restoreUserPath(t *testing.T, pwsh string, value *string) {
	t.Helper()
	script := `if ($env:JITGUARD_RESTORE_PATH_NULL -eq '1') { [Environment]::SetEnvironmentVariable('Path', $null, 'User') } else { [Environment]::SetEnvironmentVariable('Path', $env:JITGUARD_RESTORE_PATH, 'User') }`
	env := map[string]string{"JITGUARD_RESTORE_PATH_NULL": "0", "JITGUARD_RESTORE_PATH": ""}
	if value == nil {
		env["JITGUARD_RESTORE_PATH_NULL"] = "1"
	} else {
		env["JITGUARD_RESTORE_PATH"] = *value
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, pwsh, "-NoLogo", "-NoProfile", "-Command", script)
	cmd.Env = installerEnv(env)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("restore user PATH: %v\n%s", err, output)
	}
}
