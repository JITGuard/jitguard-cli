// Package homebrew renders the Homebrew tap formula for a CLI release.
package homebrew

import (
	"bufio"
	"bytes"
	"embed"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"text/template"
)

// DefaultReleaseDownloadBaseURL is the GitHub Releases download base for the CLI repository.
const DefaultReleaseDownloadBaseURL = "https://github.com/JITGuard/jitguard-cli/releases/download"

//go:embed jitguard.rb.tmpl
var templateFS embed.FS

var (
	versionPattern  = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
	checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Checksums holds the archive SHA-256 digests for the platforms Homebrew supports.
type Checksums struct {
	DarwinAmd64 string
	DarwinArm64 string
	LinuxAmd64  string
	LinuxArm64  string
}

type formulaData struct {
	Version string
	BaseURL string
	Checksums
}

// NormalizeVersion validates a semantic version and strips a leading v.
func NormalizeVersion(version string) (string, error) {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	if !versionPattern.MatchString(version) {
		return "", fmt.Errorf("invalid release version %q", version)
	}
	return version, nil
}

// ParseChecksums extracts the darwin and linux amd64/arm64 archive digests from a GoReleaser SHA256SUMS file.
func ParseChecksums(data []byte, version string) (Checksums, error) {
	wanted := map[string]*string{}
	var checksums Checksums
	wanted[fmt.Sprintf("jitguard_%s_darwin_amd64.zip", version)] = &checksums.DarwinAmd64
	wanted[fmt.Sprintf("jitguard_%s_darwin_arm64.zip", version)] = &checksums.DarwinArm64
	wanted[fmt.Sprintf("jitguard_%s_linux_amd64.zip", version)] = &checksums.LinuxAmd64
	wanted[fmt.Sprintf("jitguard_%s_linux_arm64.zip", version)] = &checksums.LinuxArm64

	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return Checksums{}, fmt.Errorf("malformed checksum line %q", scanner.Text())
		}
		digest := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		target, ok := wanted[name]
		if !ok {
			continue
		}
		if seen[name] {
			return Checksums{}, fmt.Errorf("duplicate checksum entry for %s", name)
		}
		if !checksumPattern.MatchString(digest) {
			return Checksums{}, fmt.Errorf("invalid sha256 digest for %s", name)
		}
		*target = digest
		seen[name] = true
	}
	if err := scanner.Err(); err != nil {
		return Checksums{}, fmt.Errorf("read checksums: %w", err)
	}
	for name := range wanted {
		if !seen[name] {
			return Checksums{}, fmt.Errorf("missing checksum entry for %s", name)
		}
	}
	return checksums, nil
}

// Render builds the formula text for version using the given archive checksums.
func Render(version, baseURL string, checksums Checksums) (string, error) {
	normalized, err := NormalizeVersion(version)
	if err != nil {
		return "", err
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultReleaseDownloadBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return "", fmt.Errorf("invalid release base URL %q", baseURL)
	}
	for name, digest := range map[string]string{
		"darwin_amd64": checksums.DarwinAmd64,
		"darwin_arm64": checksums.DarwinArm64,
		"linux_amd64":  checksums.LinuxAmd64,
		"linux_arm64":  checksums.LinuxArm64,
	} {
		if !checksumPattern.MatchString(digest) {
			return "", fmt.Errorf("invalid sha256 digest for %s", name)
		}
	}
	parsedTemplate, err := template.ParseFS(templateFS, "jitguard.rb.tmpl")
	if err != nil {
		return "", fmt.Errorf("parse homebrew template: %w", err)
	}
	var out bytes.Buffer
	if err := parsedTemplate.Execute(&out, formulaData{
		Version:   normalized,
		BaseURL:   baseURL,
		Checksums: checksums,
	}); err != nil {
		return "", fmt.Errorf("render homebrew formula: %w", err)
	}
	return out.String(), nil
}

// RenderFromChecksums parses a GoReleaser SHA256SUMS file and renders the formula.
func RenderFromChecksums(version, baseURL string, checksumData []byte) (string, error) {
	normalized, err := NormalizeVersion(version)
	if err != nil {
		return "", err
	}
	checksums, err := ParseChecksums(checksumData, normalized)
	if err != nil {
		return "", err
	}
	return Render(normalized, baseURL, checksums)
}
