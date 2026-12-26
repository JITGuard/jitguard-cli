// Package duration parses and formats user-supplied access durations.
package duration

import (
	"fmt"
	"math/big"
	"strings"
)

// MaxPromotionSeconds is the access engine's authoritative 48-hour promotion cap.
const MaxPromotionSeconds = 48 * 60 * 60

var suggestionLabels = []string{
	"5m", "10m", "15m", "30m", "45m", "1h", "90m", "2h",
	"4h", "8h", "12h", "24h", "48h",
}

// Suggestions returns common duration labels that fit within maxSeconds, capped at MaxPromotionSeconds.
func Suggestions(maxSeconds int) []string {
	limit := maxSeconds
	if limit <= 0 || limit > MaxPromotionSeconds {
		limit = MaxPromotionSeconds
	}
	suggestions := make([]string, 0, len(suggestionLabels))
	for _, label := range suggestionLabels {
		seconds, err := Parse(label)
		if err != nil || seconds > limit {
			continue
		}
		suggestions = append(suggestions, label)
	}
	return suggestions
}

// Parse normalises a human duration into whole seconds, accepting bare hours, s/m/h suffixes and compounds.
func Parse(input string) (int, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return 0, fmt.Errorf("invalid duration %q: enter a duration such as 2, 2h, 90m or 1.5", input)
	}
	total := new(big.Rat)
	rest := raw
	tokens := 0
	for len(rest) > 0 {
		numEnd := 0
		dotSeen := false
		for numEnd < len(rest) {
			c := rest[numEnd]
			if c >= '0' && c <= '9' {
				numEnd++
				continue
			}
			if c == '.' && !dotSeen {
				dotSeen = true
				numEnd++
				continue
			}
			break
		}
		if numEnd == 0 {
			return 0, invalidDurationError(input)
		}
		number, err := parseDecimal(rest[:numEnd])
		if err != nil {
			return 0, invalidDurationError(input)
		}
		rest = rest[numEnd:]
		unitEnd := 0
		for unitEnd < len(rest) && ((rest[unitEnd] >= 'a' && rest[unitEnd] <= 'z') || (rest[unitEnd] >= 'A' && rest[unitEnd] <= 'Z')) {
			unitEnd++
		}
		unit := strings.ToLower(rest[:unitEnd])
		rest = rest[unitEnd:]
		if unit == "" {
			if tokens > 0 || rest != "" {
				return 0, invalidDurationError(input)
			}
			unit = "h"
		}
		multiplier, ok := unitSeconds(unit)
		if !ok {
			return 0, fmt.Errorf("invalid duration %q: unknown unit %q (use s, m or h)", input, unit)
		}
		number.Mul(number, new(big.Rat).SetInt64(multiplier))
		total.Add(total, number)
		tokens++
	}
	if total.Sign() <= 0 {
		return 0, fmt.Errorf("invalid duration %q: duration must be greater than zero", input)
	}
	if total.Denom().Cmp(big.NewInt(1)) != 0 {
		return 0, fmt.Errorf("invalid duration %q: duration must be a whole number of seconds", input)
	}
	num := total.Num()
	if !num.IsInt64() || num.Int64() > int64(^uint(0)>>1) {
		return 0, fmt.Errorf("invalid duration %q: duration is too large", input)
	}
	seconds := int(num.Int64())
	if seconds < 1 {
		return 0, fmt.Errorf("invalid duration %q: duration must be greater than zero", input)
	}
	return seconds, nil
}

func invalidDurationError(input string) error {
	return fmt.Errorf("invalid duration %q: use hours (2) or a suffix such as 2h, 90m or 30s", input)
}

func parseDecimal(value string) (*big.Rat, error) {
	if value == "" {
		return nil, fmt.Errorf("empty number")
	}
	intPart := value
	fracPart := ""
	if dot := strings.IndexByte(value, '.'); dot >= 0 {
		intPart = value[:dot]
		fracPart = value[dot+1:]
	}
	if intPart == "" && fracPart == "" {
		return nil, fmt.Errorf("empty number")
	}
	if intPart == "" {
		intPart = "0"
	}
	digits := intPart + fracPart
	numerator, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return nil, fmt.Errorf("invalid number")
	}
	denominator := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(fracPart))), nil)
	return new(big.Rat).SetFrac(numerator, denominator), nil
}

func unitSeconds(unit string) (int64, bool) {
	switch unit {
	case "s", "sec", "secs", "second", "seconds":
		return 1, true
	case "m", "min", "mins", "minute", "minutes":
		return 60, true
	case "h", "hr", "hrs", "hour", "hours":
		return 3600, true
	default:
		return 0, false
	}
}

// Format renders whole seconds as a compact human label such as "2 hours" or "1 hour 30 minutes".
func Format(seconds int) string {
	if seconds <= 0 {
		return "0 seconds"
	}
	parts := make([]string, 0, 3)
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	secs := seconds % 60
	appendPart := func(value int, singular, plural string) {
		if value == 0 {
			return
		}
		noun := plural
		if value == 1 {
			noun = singular
		}
		parts = append(parts, fmt.Sprintf("%d %s", value, noun))
	}
	appendPart(hours, "hour", "hours")
	appendPart(minutes, "minute", "minutes")
	appendPart(secs, "second", "seconds")
	return strings.Join(parts, " ")
}
