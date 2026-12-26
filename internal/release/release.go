// Package release holds the canonical release asset names, version rule and platform matrix.
package release

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

//go:embed release-manifest.json
var manifestJSON []byte

// Platform identifies one release target.
type Platform struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Homebrew bool   `json:"homebrew"`
}

// String returns the os_arch platform suffix used in archive names.
func (p Platform) String() string {
	return p.OS + "_" + p.Arch
}

// Manifest is the canonical release specification.
type Manifest struct {
	Repository       string     `json:"repository"`
	Project          string     `json:"project"`
	Binary           string     `json:"binary"`
	DownloadBaseURL  string     `json:"downloadBaseUrl"`
	SigningKeyAsset  string     `json:"signingKeyAsset"`
	FormulaAsset     string     `json:"formulaAsset"`
	ArchiveTemplate  string     `json:"archiveTemplate"`
	ChecksumTemplate string     `json:"checksumTemplate"`
	VersionPattern   string     `json:"versionPattern"`
	Platforms        []Platform `json:"platforms"`
}

var current = mustParse()

func mustParse() Manifest {
	var manifest Manifest
	if err := json.Unmarshal(manifestJSON, &manifest); err != nil {
		panic(fmt.Sprintf("parse release manifest: %v", err))
	}
	if manifest.Repository == "" || manifest.Project == "" || manifest.Binary == "" ||
		manifest.DownloadBaseURL == "" || manifest.SigningKeyAsset == "" || manifest.FormulaAsset == "" ||
		manifest.ArchiveTemplate == "" || manifest.ChecksumTemplate == "" || manifest.VersionPattern == "" ||
		len(manifest.Platforms) == 0 {
		panic("release manifest is missing required fields")
	}
	if _, err := regexp.Compile(manifest.VersionPattern); err != nil {
		panic(fmt.Sprintf("compile release version pattern: %v", err))
	}
	return manifest
}

// Spec returns the canonical release specification.
func Spec() Manifest {
	manifest := current
	manifest.Platforms = append([]Platform(nil), current.Platforms...)
	return manifest
}

// HomebrewPlatforms returns the macOS and Linux targets published through Homebrew.
func (m Manifest) HomebrewPlatforms() []Platform {
	platforms := make([]Platform, 0, len(m.Platforms))
	for _, p := range m.Platforms {
		if p.Homebrew {
			platforms = append(platforms, p)
		}
	}
	return platforms
}

// ValidateVersion reports whether version matches the semantic release version rule.
func (m Manifest) ValidateVersion(version string) bool {
	matched, err := regexp.MatchString(m.VersionPattern, version)
	return err == nil && matched
}

// NormalizeVersion trims a leading v and validates the semantic version.
func (m Manifest) NormalizeVersion(raw string) (string, error) {
	version := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if !m.ValidateVersion(version) {
		return "", fmt.Errorf("invalid release version %q", version)
	}
	return version, nil
}

// ArchiveName returns the release archive name for a platform.
func (m Manifest) ArchiveName(version string, p Platform) string {
	return fillTemplate(m.ArchiveTemplate, version, p)
}

// ChecksumName returns the checksums asset name for a version.
func (m Manifest) ChecksumName(version string) string {
	return strings.ReplaceAll(m.ChecksumTemplate, "${version}", version)
}

// SignatureName returns the detached signature asset name for a version.
func (m Manifest) SignatureName(version string) string {
	return m.ChecksumName(version) + ".sig"
}

func fillTemplate(template, version string, p Platform) string {
	replacer := strings.NewReplacer(
		"${version}", version,
		"${os}", p.OS,
		"${arch}", p.Arch,
	)
	return replacer.Replace(template)
}
