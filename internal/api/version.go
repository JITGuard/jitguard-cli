package api

import "strings"

// semver is the subset of semantic versions the CLI version contract uses:
// major.minor.patch with an optional dot-separated prerelease (a leading v and
// build metadata are tolerated).
type semver struct {
	major      string
	minor      string
	patch      string
	prerelease []string
}

func parseSemver(value string) (semver, bool) {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "v")
	if idx := strings.IndexByte(value, '+'); idx >= 0 {
		value = value[:idx]
	}
	var prerelease []string
	if idx := strings.IndexByte(value, '-'); idx >= 0 {
		prerelease = strings.Split(value[idx+1:], ".")
		value = value[:idx]
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	for _, part := range parts {
		if part == "" || !isDigits(part) {
			return semver{}, false
		}
	}
	return semver{major: parts[0], minor: parts[1], patch: parts[2], prerelease: prerelease}, true
}

func isDigits(value string) bool {
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return len(value) > 0
}

func compareSemver(left, right semver) int {
	if result := compareNumericIdentifier(left.major, right.major); result != 0 {
		return result
	}
	if result := compareNumericIdentifier(left.minor, right.minor); result != 0 {
		return result
	}
	if result := compareNumericIdentifier(left.patch, right.patch); result != 0 {
		return result
	}
	// A version without prerelease has higher precedence than one with it.
	if len(left.prerelease) == 0 && len(right.prerelease) == 0 {
		return 0
	}
	if len(left.prerelease) == 0 {
		return 1
	}
	if len(right.prerelease) == 0 {
		return -1
	}
	limit := len(left.prerelease)
	if len(right.prerelease) < limit {
		limit = len(right.prerelease)
	}
	for i := 0; i < limit; i++ {
		if result := comparePrereleaseIdentifier(left.prerelease[i], right.prerelease[i]); result != 0 {
			return result
		}
	}
	switch {
	case len(left.prerelease) < len(right.prerelease):
		return -1
	case len(left.prerelease) > len(right.prerelease):
		return 1
	default:
		return 0
	}
}

func compareNumericIdentifier(left, right string) int {
	left = strings.TrimLeft(left, "0")
	right = strings.TrimLeft(right, "0")
	if left == "" {
		left = "0"
	}
	if right == "" {
		right = "0"
	}
	if len(left) != len(right) {
		if len(left) < len(right) {
			return -1
		}
		return 1
	}
	return strings.Compare(left, right)
}

func comparePrereleaseIdentifier(left, right string) int {
	leftNumeric := isDigits(left)
	rightNumeric := isDigits(right)
	switch {
	case leftNumeric && rightNumeric:
		return compareNumericIdentifier(left, right)
	case leftNumeric:
		return -1
	case rightNumeric:
		return 1
	default:
		return strings.Compare(left, right)
	}
}
