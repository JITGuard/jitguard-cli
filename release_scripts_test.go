package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/release"
)

func writeCompleteReleaseAssets(t *testing.T, f *installerFixture) string {
	t.Helper()
	spec := release.Spec()
	var checksums bytes.Buffer
	names := make([]string, 0, len(spec.Platforms)+1)
	for _, platform := range spec.Platforms {
		name := spec.ArchiveName(f.version, platform)
		archive := zipReleaseFixture(t, "jitguard", []byte("fixture for "+platform.String()))
		f.setFile(name, archive)
		digest := sha256.Sum256(archive)
		fmt.Fprintf(&checksums, "%s  %s\n", hex.EncodeToString(digest[:]), name)
		names = append(names, name)
	}
	f.setChecksums(checksums.Bytes())
	names = append(names, f.checksumFile())

	dir := t.TempDir()
	for _, name := range names {
		data, ok := f.getFile(name)
		if !ok {
			t.Fatalf("fixture asset missing: %s", name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatalf("write fixture asset %s: %v", name, err)
		}
	}
	return dir
}

func runVerifyReleaseAssets(t *testing.T, tag, dir string) (int, string, string) {
	t.Helper()
	return runProcess(t, "bash", map[string]string{}, scriptPath(t, "verify-release-assets.sh"), tag, dir)
}

func TestVerifyReleaseAssetsScriptAcceptsRelease(t *testing.T) {
	f := newInstallerFixture(t)
	assetsDir := writeCompleteReleaseAssets(t, f)
	code, stdout, stderr := runVerifyReleaseAssets(t, f.tag, assetsDir)
	if code != 0 {
		t.Fatalf("verify-release-assets.sh exit = %d, stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "Verified release "+f.tag) {
		t.Fatalf("stdout = %q, want verification message", stdout)
	}
}

func TestVerifyReleaseAssetsScriptRejectsTamperedArchive(t *testing.T) {
	f := newInstallerFixture(t)
	assetsDir := writeCompleteReleaseAssets(t, f)
	archivePath := filepath.Join(assetsDir, f.archiveFile())
	data, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read archive fixture: %v", err)
	}
	if err := os.WriteFile(archivePath, append(data, 0), 0o644); err != nil {
		t.Fatalf("tamper archive fixture: %v", err)
	}
	code, stdout, stderr := runVerifyReleaseAssets(t, f.tag, assetsDir)
	if code == 0 {
		t.Fatalf("verify-release-assets.sh accepted tampered archive; stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, "release archive checksum verification failed") {
		t.Fatalf("stderr = %q, want checksum verification failure", stderr)
	}
}

func TestVerifyReleaseAssetsScriptRejectsMalformedChecksums(t *testing.T) {
	f := newInstallerFixture(t)
	assetsDir := writeCompleteReleaseAssets(t, f)
	checksumPath := filepath.Join(assetsDir, f.checksumFile())
	data, err := os.ReadFile(checksumPath)
	if err != nil {
		t.Fatalf("read checksum fixture: %v", err)
	}
	if err := os.WriteFile(checksumPath, append(data, []byte("tampered\n")...), 0o644); err != nil {
		t.Fatalf("tamper checksum fixture: %v", err)
	}
	code, stdout, stderr := runVerifyReleaseAssets(t, f.tag, assetsDir)
	if code == 0 {
		t.Fatalf("verify-release-assets.sh accepted malformed checksums; stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, "release archive checksum verification failed") {
		t.Fatalf("stderr = %q, want checksum verification failure", stderr)
	}
}

func TestVerifyReleaseAssetsScriptRejectsMissingArchive(t *testing.T) {
	f := newInstallerFixture(t)
	assetsDir := writeCompleteReleaseAssets(t, f)
	if err := os.Remove(filepath.Join(assetsDir, f.archiveFile())); err != nil {
		t.Fatalf("remove archive fixture: %v", err)
	}
	code, stdout, stderr := runVerifyReleaseAssets(t, f.tag, assetsDir)
	if code == 0 {
		t.Fatalf("verify-release-assets.sh accepted missing archive; stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, "missing release asset") {
		t.Fatalf("stderr = %q, want missing archive failure", stderr)
	}
}

func TestInstallerScriptsUseReleaseManifestTemplates(t *testing.T) {
	spec := release.Spec()
	checks := []struct {
		path  string
		wants []string
	}{
		{
			path: "scripts/install.sh",
			wants: []string{
				spec.ArchiveTemplate,
				spec.ChecksumTemplate,
				spec.VersionPattern,
				spec.Repository,
			},
		},
		{
			path: "scripts/install.ps1",
			wants: []string{
				spec.ArchiveTemplate,
				spec.ChecksumTemplate,
				spec.VersionPattern,
				spec.Repository,
			},
		},
		{
			path: "scripts/release-common.sh",
			wants: []string{
				spec.ArchiveTemplate,
				spec.ChecksumTemplate,
				spec.VersionPattern,
				spec.Repository,
				spec.DownloadBaseURL,
			},
		},
	}
	for _, check := range checks {
		data, err := os.ReadFile(check.path)
		if err != nil {
			t.Fatalf("read %s: %v", check.path, err)
		}
		content := string(data)
		for _, want := range check.wants {
			if !strings.Contains(content, want) {
				t.Errorf("%s does not contain canonical release value %q", check.path, want)
			}
		}
		for _, platform := range spec.Platforms {
			if check.path == "scripts/install.sh" && platform.OS == "windows" {
				continue
			}
			if !strings.Contains(content, platform.OS) || !strings.Contains(content, platform.Arch) {
				t.Errorf("%s does not reference platform %s", check.path, platform)
			}
		}
	}

	commonData, err := os.ReadFile("scripts/release-common.sh")
	if err != nil {
		t.Fatalf("read release-common.sh: %v", err)
	}
	for _, platform := range spec.Platforms {
		entry := platform.OS + " " + platform.Arch
		if !strings.Contains(string(commonData), entry) {
			t.Errorf("scripts/release-common.sh platform list missing %q", entry)
		}
	}
}
