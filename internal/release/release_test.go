package release_test

import (
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/release"
)

func TestSpecListsAllPlatforms(t *testing.T) {
	spec := release.Spec()
	want := []string{
		"darwin_amd64",
		"darwin_arm64",
		"linux_amd64",
		"linux_arm64",
		"windows_amd64",
		"windows_arm64",
	}
	if len(spec.Platforms) != len(want) {
		t.Fatalf("platform count = %d, want %d", len(spec.Platforms), len(want))
	}
	for i, platform := range spec.Platforms {
		if got := platform.String(); got != want[i] {
			t.Errorf("platform %d = %q, want %q", i, got, want[i])
		}
	}
}

func TestAssetNames(t *testing.T) {
	spec := release.Spec()
	platform := release.Platform{OS: "linux", Arch: "amd64"}
	if got, want := spec.ArchiveName("0.1.0", platform), "jitguard_0.1.0_linux_amd64.zip"; got != want {
		t.Errorf("archive name = %q, want %q", got, want)
	}
	if got, want := spec.ChecksumName("0.1.0"), "jitguard_0.1.0_SHA256SUMS"; got != want {
		t.Errorf("checksum name = %q, want %q", got, want)
	}
}

func TestNormalizeVersion(t *testing.T) {
	spec := release.Spec()
	cases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "v0.1.0", want: "0.1.0"},
		{raw: "0.1.0-next.1", want: "0.1.0-next.1"},
		{raw: "v1.2.3+build.4", want: "1.2.3+build.4"},
		{raw: "../escape", wantErr: true},
		{raw: "v", wantErr: true},
		{raw: "1.2", wantErr: true},
	}
	for _, tc := range cases {
		got, err := spec.NormalizeVersion(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeVersion(%q) = %q, want error", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeVersion(%q) error: %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
