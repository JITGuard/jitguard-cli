package homebrew

import (
	"strings"
	"testing"
)

func fixtureChecksums() string {
	return strings.Join([]string{
		"1111111111111111111111111111111111111111111111111111111111111111  jitguard_0.1.0_darwin_amd64.zip",
		"2222222222222222222222222222222222222222222222222222222222222222  jitguard_0.1.0_darwin_arm64.zip",
		"3333333333333333333333333333333333333333333333333333333333333333  jitguard_0.1.0_linux_amd64.zip",
		"4444444444444444444444444444444444444444444444444444444444444444  jitguard_0.1.0_linux_arm64.zip",
		"5555555555555555555555555555555555555555555555555555555555555555  jitguard_0.1.0_windows_amd64.zip",
		"6666666666666666666666666666666666666666666666666666666666666666  jitguard_0.1.0_windows_arm64.zip",
	}, "\n") + "\n"
}

func TestRenderFormula(t *testing.T) {
	formula, err := RenderFromChecksums("0.1.0", "https://github.com/JITGuard/jitguard-cli/releases/download", []byte(fixtureChecksums()))
	if err != nil {
		t.Fatalf("RenderFromChecksums error = %v", err)
	}
	for _, want := range []string{
		"class Jitguard < Formula",
		`version "0.1.0"`,
		"on_macos do",
		"on_linux do",
		`url "https://github.com/JITGuard/jitguard-cli/releases/download/v0.1.0/jitguard_0.1.0_darwin_amd64.zip"`,
		`sha256 "1111111111111111111111111111111111111111111111111111111111111111"`,
		`url "https://github.com/JITGuard/jitguard-cli/releases/download/v0.1.0/jitguard_0.1.0_darwin_arm64.zip"`,
		`sha256 "2222222222222222222222222222222222222222222222222222222222222222"`,
		`url "https://github.com/JITGuard/jitguard-cli/releases/download/v0.1.0/jitguard_0.1.0_linux_amd64.zip"`,
		`sha256 "3333333333333333333333333333333333333333333333333333333333333333"`,
		`url "https://github.com/JITGuard/jitguard-cli/releases/download/v0.1.0/jitguard_0.1.0_linux_arm64.zip"`,
		`sha256 "4444444444444444444444444444444444444444444444444444444444444444"`,
		`bin.install "jitguard"`,
		`system "#{bin}/jitguard", "version"`,
	} {
		if !strings.Contains(formula, want) {
			t.Errorf("formula missing %q\n%s", want, formula)
		}
	}
	if strings.Contains(formula, "{{") {
		t.Errorf("formula contains unrendered template markers:\n%s", formula)
	}
}

func TestRenderFormulaFromChecksumsWithVPrefixAndTrailingSlash(t *testing.T) {
	formula, err := RenderFromChecksums("v0.1.0", "http://127.0.0.1:8080/download/", []byte(fixtureChecksums()))
	if err != nil {
		t.Fatalf("RenderFromChecksums error = %v", err)
	}
	if !strings.Contains(formula, `url "http://127.0.0.1:8080/download/v0.1.0/jitguard_0.1.0_linux_amd64.zip"`) {
		t.Fatalf("formula URL not normalised:\n%s", formula)
	}
}

func TestParseChecksumsRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "missing archive",
			data: strings.ReplaceAll(fixtureChecksums(), "jitguard_0.1.0_linux_arm64.zip", "jitguard_0.1.0_linux_386.zip"),
			want: "missing checksum entry",
		},
		{
			name: "invalid digest",
			data: strings.Replace(fixtureChecksums(), "1111111111111111111111111111111111111111111111111111111111111111", "not-a-digest", 1),
			want: "invalid sha256 digest",
		},
		{
			name: "duplicate entry",
			data: fixtureChecksums() + "7777777777777777777777777777777777777777777777777777777777777777  jitguard_0.1.0_darwin_amd64.zip\n",
			want: "duplicate checksum entry",
		},
		{
			name: "malformed line",
			data: "only-one-field\n",
			want: "malformed checksum line",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := RenderFromChecksums("0.1.0", DefaultReleaseDownloadBaseURL, []byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("RenderFromChecksums error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestRenderRejectsInvalidVersionAndURL(t *testing.T) {
	checksums, err := ParseChecksums([]byte(fixtureChecksums()), "0.1.0")
	if err != nil {
		t.Fatalf("ParseChecksums error = %v", err)
	}
	if _, err := Render("0.1.0\nfoo", DefaultReleaseDownloadBaseURL, checksums); err == nil {
		t.Fatal("Render accepted a version with a newline")
	}
	if _, err := Render("0.1.0", "ftp://example.com", checksums); err == nil {
		t.Fatal("Render accepted a non-HTTP base URL")
	}
}
