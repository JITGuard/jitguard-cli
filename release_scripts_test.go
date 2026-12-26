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
	names := make([]string, 0, len(spec.Platforms)+3)
	for _, platform := range spec.Platforms {
		name := spec.ArchiveName(f.version, platform)
		archive := zipReleaseFixture(t, "jitguard", []byte("fixture for "+platform.String()))
		f.setFile(name, archive)
		digest := sha256.Sum256(archive)
		fmt.Fprintf(&checksums, "%s  %s\n", hex.EncodeToString(digest[:]), name)
		names = append(names, name)
	}
	f.setChecksumsAndSign(t, checksums.Bytes())
	names = append(names, f.checksumFile(), f.signatureFile(), f.publicKeyFile())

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

func TestVerifyReleaseAssetsScriptAcceptsSignedRelease(t *testing.T) {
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

func TestVerifyReleaseAssetsScriptRejectsTamperedChecksums(t *testing.T) {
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
		t.Fatalf("verify-release-assets.sh accepted tampered checksums; stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, "GPG signature verification failed") {
		t.Fatalf("stderr = %q, want GPG verification failure", stderr)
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
	if !strings.Contains(stderr, "missing release asset") && !strings.Contains(stderr, "checksum verification failed") {
		t.Fatalf("stderr = %q, want missing archive failure", stderr)
	}
}

func runReleaseSignatureVerification(t *testing.T, gnupgHome, signature, data, expected string) (int, string, string) {
	t.Helper()
	script := `source "$1"; release_verify_gpg_signature "$2" "$3" "$4" "verify-test"`
	return runProcess(t, "bash", map[string]string{"GNUPGHOME": gnupgHome}, "-c", script, "_",
		scriptPath(t, "release-common.sh"), signature, data, expected)
}

func TestReleaseCommonVerificationRequiresExpectedFingerprint(t *testing.T) {
	f := newInstallerFixture(t)
	assetsDir := writeCompleteReleaseAssets(t, f)
	signature := filepath.Join(assetsDir, f.signatureFile())
	checksums := filepath.Join(assetsDir, f.checksumFile())

	code, stdout, stderr := runReleaseSignatureVerification(t, f.gnupgHome, signature, checksums, f.fingerprint)
	if code != 0 {
		t.Fatalf("verification with expected fingerprint failed: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runReleaseSignatureVerification(t, f.gnupgHome, signature, checksums, strings.Repeat("A", 40))
	if code == 0 || !strings.Contains(stderr, "fingerprint mismatch") {
		t.Fatalf("verification with wrong fingerprint exit=%d stdout=%q stderr=%q, want fingerprint mismatch", code, stdout, stderr)
	}
}

func TestReleaseCommonVerificationRejectsSignatureFromAnotherKeyInKeyring(t *testing.T) {
	f := newInstallerFixture(t)
	runFixtureGPG(t, f.gnupgHome,
		"--batch", "--no-tty", "--pinentry-mode", "loopback", "--passphrase", installerFixturePassphrase,
		"--quick-generate-key", "JITGuard Wrong Signing <wrong@jitguard.local>", "ed25519", "sign", "1d",
	)
	listing := runFixtureGPG(t, f.gnupgHome, "--batch", "--with-colons", "--list-secret-keys")
	wrongFingerprint := ""
	for _, line := range strings.Split(string(listing), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) > 9 && fields[0] == "fpr" && fields[9] != f.fingerprint {
			wrongFingerprint = fields[9]
			break
		}
	}
	if wrongFingerprint == "" {
		t.Fatal("could not determine wrong-key fingerprint")
	}
	workDir := t.TempDir()
	dataPath := filepath.Join(workDir, "data")
	signaturePath := filepath.Join(workDir, "data.sig")
	if err := os.WriteFile(dataPath, []byte("signed by another key\n"), 0o600); err != nil {
		t.Fatalf("write data: %v", err)
	}
	runFixtureGPG(t, f.gnupgHome,
		"--batch", "--no-tty", "--yes", "--pinentry-mode", "loopback", "--passphrase", installerFixturePassphrase,
		"--local-user", wrongFingerprint, "--detach-sign", "--output", signaturePath, dataPath,
	)
	code, stdout, stderr := runReleaseSignatureVerification(t, f.gnupgHome, signaturePath, dataPath, f.fingerprint)
	if code == 0 || !strings.Contains(stderr, "fingerprint mismatch") {
		t.Fatalf("verification accepted another key's signature: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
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
				spec.SigningKeyAsset,
				spec.Repository,
			},
		},
		{
			path: "scripts/install.ps1",
			wants: []string{
				spec.ArchiveTemplate,
				spec.ChecksumTemplate,
				spec.VersionPattern,
				spec.SigningKeyAsset,
				spec.Repository,
			},
		},
		{
			path: "scripts/release-common.sh",
			wants: []string{
				spec.ArchiveTemplate,
				spec.ChecksumTemplate,
				spec.VersionPattern,
				spec.SigningKeyAsset,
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
