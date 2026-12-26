package duration_test

import (
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/duration"
)

func TestParseNormalisesDurations(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{input: "2", want: 7200},
		{input: "2h", want: 7200},
		{input: "2H", want: 7200},
		{input: "90m", want: 5400},
		{input: "1.5", want: 5400},
		{input: "1.5h", want: 5400},
		{input: "30s", want: 30},
		{input: "1800s", want: 1800},
		{input: "1h30m", want: 5400},
		{input: "0.5", want: 1800},
		{input: "  45m  ", want: 2700},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := duration.Parse(tt.input)
			if err != nil {
				t.Fatalf("Parse(%q) error = %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("Parse(%q) = %d, want %d", tt.input, got, tt.want)
			}
		})
	}
}

func TestParseRejectsInvalidDurations(t *testing.T) {
	for _, input := range []string{"", "abc", "0", "-1", "2x", "1.2.3h", "0.001h", "1h30", "soon"} {
		t.Run(input, func(t *testing.T) {
			if got, err := duration.Parse(input); err == nil {
				t.Fatalf("Parse(%q) = %d, want error", input, got)
			} else if !strings.Contains(err.Error(), "invalid duration") {
				t.Fatalf("Parse(%q) error = %q, want invalid duration", input, err)
			}
		})
	}
}

func TestFormatRendersHumansLabels(t *testing.T) {
	tests := []struct {
		seconds int
		want    string
	}{
		{seconds: 7200, want: "2 hours"},
		{seconds: 3600, want: "1 hour"},
		{seconds: 5400, want: "1 hour 30 minutes"},
		{seconds: 45, want: "45 seconds"},
		{seconds: 172800, want: "48 hours"},
	}
	for _, tt := range tests {
		if got := duration.Format(tt.seconds); got != tt.want {
			t.Fatalf("Format(%d) = %q, want %q", tt.seconds, got, tt.want)
		}
	}
}
