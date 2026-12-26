package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func buildBinary(t *testing.T) string {
	t.Helper()
	name := "jitguard"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(t.TempDir(), name)
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build error = %v\n%s", err, output)
	}
	return binary
}

func runBinary(t *testing.T, binary string, extraEnv []string, args ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run %v error = %v; stderr=%q", args, err, stderr.String())
		}
		code = exitErr.ExitCode()
	}
	if ctx.Err() != nil {
		t.Fatalf("run %v did not finish: %v", args, ctx.Err())
	}
	return code, stdout.String(), stderr.String()
}

func runBinaryTo(t *testing.T, binary string, stdout io.Writer, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdout = stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run %v error = %v; stderr=%q", args, err, stderr.String())
		}
		code = exitErr.ExitCode()
	}
	if ctx.Err() != nil {
		t.Fatalf("run %v did not finish: %v", args, ctx.Err())
	}
	return code, stderr.String()
}

func writeSmokeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func smokeDeviceBody() map[string]any {
	return map[string]any{
		"deviceCode":          "jgi_cli_dc_smoke-device-code",
		"userCode":            "SMOK-CODE",
		"phrase":              "smoke-test-phrase",
		"expiresInSeconds":    120,
		"pollIntervalSeconds": 1,
		"expiresAt":           time.Now().Add(2 * time.Minute).UTC().Format(time.RFC3339),
	}
}

func smokeTokenBody() map[string]any {
	return map[string]any{
		"accessToken":          "jgi_cli_at_smoke-access",
		"refreshToken":         "jgi_cli_rt_smoke-refresh",
		"tokenType":            "Bearer",
		"accessTokenExpiresAt": time.Now().Add(15 * time.Minute).UTC().Format(time.RFC3339),
		"expiresInSeconds":     900,
		"sessionId":            "session-smoke",
	}
}

func TestCompiledBinarySmokeAgainstFakeAPI(t *testing.T) {
	binary := buildBinary(t)

	t.Run("version json", func(t *testing.T) {
		code, stdout, stderr := runBinary(t, binary, nil, "version", "--json")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(stdout), &body); err != nil {
			t.Fatalf("version --json stdout = %q: %v", stdout, err)
		}
		if body["version"] != "0.1.0" {
			t.Fatalf("version JSON = %v, want 0.1.0", body)
		}
		if stderr != "" {
			t.Fatalf("version --json stderr = %q, want empty", stderr)
		}
	})

	t.Run("request incomplete input is non-interactive without a TTY", func(t *testing.T) {
		code, stdout, stderr := runBinary(t, binary, nil, "request", "267047063437")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stdout=%q stderr=%q", code, stdout, stderr)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty on usage error", stdout)
		}
		if !strings.Contains(stderr, "Usage: jitguard request") {
			t.Fatalf("stderr = %q, want request usage", stderr)
		}

		code, stdout, stderr = runBinary(t, binary, nil)
		if code != 2 {
			t.Fatalf("bare exit code = %d, want 2; stdout=%q stderr=%q", code, stdout, stderr)
		}
		if !strings.Contains(stderr, "Usage: jitguard") {
			t.Fatalf("bare stderr = %q, want root usage", stderr)
		}
	})

	t.Run("character-device stdout is non-interactive", func(t *testing.T) {
		devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("open %s: %v", os.DevNull, err)
		}
		defer devNull.Close()

		code, stderr := runBinaryTo(t, binary, devNull)
		if code != 2 || !strings.Contains(stderr, "Usage: jitguard") {
			t.Fatalf("bare with %s stdout: code=%d stderr=%q, want usage exit 2", os.DevNull, code, stderr)
		}

		code, stderr = runBinaryTo(t, binary, devNull, "request", "267047063437")
		if code != 2 || !strings.Contains(stderr, "Usage: jitguard request") {
			t.Fatalf("partial request with %s stdout: code=%d stderr=%q, want request usage exit 2", os.DevNull, code, stderr)
		}
	})

	t.Run("login denied against fake API", func(t *testing.T) {
		var deviceCalls, tokenCalls int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/cli/auth/device":
				deviceCalls++
				writeSmokeJSON(w, http.StatusOK, smokeDeviceBody())
			case "/api/v1/cli/auth/token":
				tokenCalls++
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"title":     "Bad Request",
					"status":    400,
					"error":     "access_denied",
					"detail":    "The enrolment was refused.",
					"requestId": "req-smoke",
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		code, stdout, stderr := runBinary(t, binary, nil, "login", "--json", "--endpoint", server.URL)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, stdout, stderr)
		}
		if deviceCalls != 1 || tokenCalls != 1 {
			t.Fatalf("device calls = %d, token calls = %d, want 1 and 1", deviceCalls, tokenCalls)
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &event); err != nil {
			t.Fatalf("login --json stdout = %q: %v", stdout, err)
		}
		if event["event"] != "device_authorization" || event["userCode"] != "SMOK-CODE" || event["instruction"] != "/jit enroll SMOK-CODE" {
			t.Fatalf("device event = %v", event)
		}
		if !strings.Contains(stderr, "denied") || !strings.Contains(stderr, "Slack") {
			t.Fatalf("stderr = %q, want clear denied message", stderr)
		}
		if strings.Contains(stdout, "jgi_cli_at_smoke-access") || strings.Contains(stderr, "jgi_cli_at_smoke-access") {
			t.Fatalf("token leaked: stdout=%q stderr=%q", stdout, stderr)
		}
	})

	if runtime.GOOS == "linux" {
		t.Run("login stores fallback file", func(t *testing.T) {
			temp := t.TempDir()
			home := filepath.Join(temp, "home")
			configDir := filepath.Join(temp, "config")
			for _, dir := range []string{home, configDir} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatalf("MkdirAll(%s) error = %v", dir, err)
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/cli/auth/device":
					writeSmokeJSON(w, http.StatusOK, smokeDeviceBody())
				case "/api/v1/cli/auth/token":
					writeSmokeJSON(w, http.StatusOK, smokeTokenBody())
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			env := []string{
				"HOME=" + home,
				"XDG_CONFIG_HOME=" + configDir,
				"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(temp, "no-session-bus"),
				"JITGUARD_ENDPOINT=",
			}
			code, stdout, stderr := runBinary(t, binary, env, "login", "--endpoint", server.URL)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0; stdout=%q stderr=%q", code, stdout, stderr)
			}
			if !strings.Contains(stdout, "/jit enroll SMOK-CODE") || !strings.Contains(stdout, "Logged in") {
				t.Fatalf("stdout = %q, want enrollment instruction and success", stdout)
			}
			credentialsPath := filepath.Join(configDir, "jitguard-cli", "credentials.json")
			if !strings.Contains(stderr, "OS keychain is unavailable") || !strings.Contains(stderr, credentialsPath) {
				t.Fatalf("stderr = %q, want fallback warning with %s", stderr, credentialsPath)
			}
			info, err := os.Stat(credentialsPath)
			if err != nil {
				t.Fatalf("Stat(%s) error = %v", credentialsPath, err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Fatalf("credentials file mode = %o, want 600", got)
			}
			data, err := os.ReadFile(credentialsPath)
			if err != nil {
				t.Fatalf("ReadFile(%s) error = %v", credentialsPath, err)
			}
			var stored map[string]map[string]any
			if err := json.Unmarshal(data, &stored); err != nil {
				t.Fatalf("credentials file is not JSON: %v", err)
			}
			if _, ok := stored[server.URL+"/api/v1/cli"]; !ok {
				t.Fatalf("stored endpoints = %v, want %s", stored, server.URL+"/api/v1/cli")
			}
			if strings.Contains(stdout, "jgi_cli_at_smoke-access") || strings.Contains(stderr, "jgi_cli_at_smoke-access") {
				t.Fatalf("token leaked: stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
}
