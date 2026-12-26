package homebrew

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/release"
)

// Checksums holds validated archive SHA-256 digests keyed by release platform.
type Checksums struct {
	digests map[release.Platform]string
}

// ParseChecksums extracts Homebrew archive digests from a GoReleaser SHA256SUMS file.
func ParseChecksums(data []byte, version string) (Checksums, error) {
	spec := release.Spec()
	platforms := spec.HomebrewPlatforms()
	expectedArchives := make(map[string]release.Platform, len(platforms))
	for _, platform := range platforms {
		expectedArchives[spec.ArchiveName(version, platform)] = platform
	}
	digests := make(map[release.Platform]string, len(platforms))
	seen := make(map[release.Platform]bool, len(platforms))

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
		platform, ok := expectedArchives[name]
		if !ok {
			continue
		}
		if seen[platform] {
			return Checksums{}, fmt.Errorf("duplicate checksum entry for %s", name)
		}
		if !checksumPattern.MatchString(digest) {
			return Checksums{}, fmt.Errorf("invalid sha256 digest for %s", name)
		}
		digests[platform] = digest
		seen[platform] = true
	}
	if err := scanner.Err(); err != nil {
		return Checksums{}, fmt.Errorf("read checksums: %w", err)
	}
	for _, platform := range platforms {
		if !seen[platform] {
			return Checksums{}, fmt.Errorf("missing checksum entry for %s", spec.ArchiveName(version, platform))
		}
	}
	return Checksums{digests: digests}, nil
}

func (c Checksums) validate(spec release.Manifest, version string) error {
	for _, platform := range spec.HomebrewPlatforms() {
		name := spec.ArchiveName(version, platform)
		digest, ok := c.digests[platform]
		if !ok {
			return fmt.Errorf("missing checksum entry for %s", name)
		}
		if !checksumPattern.MatchString(digest) {
			return fmt.Errorf("invalid sha256 digest for %s", name)
		}
	}
	return nil
}
