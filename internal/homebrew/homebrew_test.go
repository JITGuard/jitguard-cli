package homebrew

import (
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/release"
	"github.com/JITGuard/jitguard-cli/internal/release/releasetest"
)

func TestRenderFormula(t *testing.T) {
	formula, err := RenderFromChecksums("0.1.0", "https://github.com/JITGuard/jitguard-cli/releases/download", releasetest.Checksums("0.1.0"))
	if err != nil {
		t.Fatalf("RenderFromChecksums error = %v", err)
	}
	for _, want := range []string{
		"class Jitguard < Formula",
		`version "0.1.0"`,
		"on_macos do",
		"on_linux do",
		"if Hardware::CPU.intel?",
		"if Hardware::CPU.arm?",
		"if Hardware::CPU.intel? && Hardware::CPU.is_64_bit?",
		"if Hardware::CPU.arm? && Hardware::CPU.is_64_bit?",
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
	formula, err := RenderFromChecksums("v0.1.0", "http://127.0.0.1:8080/download/", releasetest.Checksums("0.1.0"))
	if err != nil {
		t.Fatalf("RenderFromChecksums error = %v", err)
	}
	if !strings.Contains(formula, `url "http://127.0.0.1:8080/download/v0.1.0/jitguard_0.1.0_linux_amd64.zip"`) {
		t.Fatalf("formula URL not normalised:\n%s", formula)
	}
}

func TestParseChecksumsRejectsInvalidInput(t *testing.T) {
	spec := release.Spec()
	platforms := spec.HomebrewPlatforms()
	fixture := string(releasetest.Checksums("0.1.0"))
	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "missing archive",
			data: strings.ReplaceAll(fixture, spec.ArchiveName("0.1.0", platforms[3]), "jitguard_0.1.0_linux_386.zip"),
			want: "missing checksum entry",
		},
		{
			name: "invalid digest",
			data: strings.Replace(fixture, strings.Repeat("1", 64), "not-a-digest", 1),
			want: "invalid sha256 digest",
		},
		{
			name: "duplicate entry",
			data: fixture + strings.Repeat("7", 64) + "  " + spec.ArchiveName("0.1.0", platforms[0]) + "\n",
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
			if _, err := RenderFromChecksums("0.1.0", DefaultReleaseDownloadBaseURL(), []byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("RenderFromChecksums error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestRenderRejectsInvalidVersion(t *testing.T) {
	checksums, err := ParseChecksums(releasetest.Checksums("0.1.0"), "0.1.0")
	if err != nil {
		t.Fatalf("ParseChecksums error = %v", err)
	}
	if _, err := Render("0.1.0\nfoo", DefaultReleaseDownloadBaseURL(), checksums); err == nil {
		t.Fatal("Render accepted a version with a newline")
	}
}

func TestRenderRejectsInvalidBaseURL(t *testing.T) {
	checksums, err := ParseChecksums(releasetest.Checksums("0.1.0"), "0.1.0")
	if err != nil {
		t.Fatalf("ParseChecksums error = %v", err)
	}
	if _, err := Render("0.1.0", "ftp://example.com", checksums); err == nil {
		t.Fatal("Render accepted a non-HTTP base URL")
	}
}

func TestRenderRejectsInvalidChecksum(t *testing.T) {
	checksums, err := ParseChecksums(releasetest.Checksums("0.1.0"), "0.1.0")
	if err != nil {
		t.Fatalf("ParseChecksums error = %v", err)
	}
	platform := release.Spec().HomebrewPlatforms()[0]
	checksums.digests[platform] = "not-a-digest"
	if _, err := Render("0.1.0", DefaultReleaseDownloadBaseURL(), checksums); err == nil || !strings.Contains(err.Error(), "invalid sha256 digest") {
		t.Fatalf("Render error = %v, want invalid sha256 digest", err)
	}
}
