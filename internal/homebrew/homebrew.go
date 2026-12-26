// Package homebrew renders the Homebrew tap formula for a CLI release.
package homebrew

import (
	"embed"
	"regexp"

	"github.com/JITGuard/jitguard-cli/internal/release"
)

//go:embed jitguard.rb.tmpl
var templateFS embed.FS

// DefaultReleaseDownloadBaseURL is the GitHub Releases download base for the CLI repository.
func DefaultReleaseDownloadBaseURL() string {
	return release.Spec().DownloadBaseURL
}

var checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// NormalizeVersion validates a semantic version and strips a leading v.
func NormalizeVersion(version string) (string, error) {
	return release.Spec().NormalizeVersion(version)
}
