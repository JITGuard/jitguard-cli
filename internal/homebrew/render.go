package homebrew

import (
	"bytes"
	"fmt"
	"net/url"
	"strings"
	"text/template"

	"github.com/JITGuard/jitguard-cli/internal/release"
)

type formulaArchive struct {
	URL      string
	SHA256   string
	CPUCheck string
}

type formulaData struct {
	Version        string
	BaseURL        string
	DarwinArchives []formulaArchive
	LinuxArchives  []formulaArchive
}

// Render builds the formula text for version using the given archive checksums.
func Render(version, baseURL string, checksums Checksums) (string, error) {
	normalized, err := NormalizeVersion(version)
	if err != nil {
		return "", err
	}
	spec := release.Spec()
	if err := checksums.validate(spec, normalized); err != nil {
		return "", err
	}
	return renderFormula(spec, normalized, baseURL, checksums)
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
	return renderFormula(release.Spec(), normalized, baseURL, checksums)
}

func renderFormula(spec release.Manifest, version, baseURL string, checksums Checksums) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = spec.DownloadBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return "", fmt.Errorf("invalid release base URL %q", baseURL)
	}

	data := formulaData{Version: version, BaseURL: baseURL}
	for _, platform := range spec.HomebrewPlatforms() {
		digest, ok := checksums.digests[platform]
		if !ok {
			return "", fmt.Errorf("missing checksum entry for %s", spec.ArchiveName(version, platform))
		}
		archive := formulaArchive{
			URL:      fmt.Sprintf("%s/v%s/%s", baseURL, version, spec.ArchiveName(version, platform)),
			SHA256:   digest,
			CPUCheck: cpuCheck(platform),
		}
		if platform.OS == "darwin" {
			data.DarwinArchives = append(data.DarwinArchives, archive)
		} else {
			data.LinuxArchives = append(data.LinuxArchives, archive)
		}
	}

	parsedTemplate, err := template.ParseFS(templateFS, "jitguard.rb.tmpl")
	if err != nil {
		return "", fmt.Errorf("parse homebrew template: %w", err)
	}
	var out bytes.Buffer
	if err := parsedTemplate.Execute(&out, data); err != nil {
		return "", fmt.Errorf("render homebrew formula: %w", err)
	}
	return out.String(), nil
}

func cpuCheck(platform release.Platform) string {
	base := "Hardware::CPU.intel?"
	if platform.Arch == "arm64" {
		base = "Hardware::CPU.arm?"
	}
	if platform.OS == "linux" {
		return base + " && Hardware::CPU.is_64_bit?"
	}
	return base
}
