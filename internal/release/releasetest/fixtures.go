// Package releasetest provides deterministic release fixtures for tests.
package releasetest

import (
	"fmt"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/release"
)

// Checksums returns a deterministic SHA256SUMS body covering every release platform.
func Checksums(version string) []byte {
	spec := release.Spec()
	lines := make([]string, 0, len(spec.Platforms))
	for index, platform := range spec.Platforms {
		digest := strings.Repeat(fmt.Sprintf("%x", index+1), 64)
		lines = append(lines, fmt.Sprintf("%s  %s", digest, spec.ArchiveName(version, platform)))
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}
