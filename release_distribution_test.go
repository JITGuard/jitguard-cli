package main_test

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/release"
)

func yamlListAfterKey(t *testing.T, content, key string) []string {
	t.Helper()
	lines := strings.Split(content, "\n")
	items := []string{}
	inList := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == key+":" {
			inList = true
			continue
		}
		if !inList {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") {
			items = append(items, strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		break
	}
	if len(items) == 0 {
		t.Fatalf("no list items found after %q", key)
	}
	return items
}

func sameStringSet(got, want []string) bool {
	toSet := func(values []string) map[string]bool {
		set := map[string]bool{}
		for _, value := range values {
			set[value] = true
		}
		return set
	}
	a := toSet(got)
	b := toSet(want)
	if len(a) != len(b) {
		return false
	}
	for key := range a {
		if !b[key] {
			return false
		}
	}
	return true
}

func TestGoReleaserConfigMatchesReleaseManifest(t *testing.T) {
	spec := release.Spec()
	data, err := os.ReadFile(".goreleaser.yml")
	if err != nil {
		t.Fatalf("read .goreleaser.yml: %v", err)
	}
	content := string(data)

	archiveName := strings.TrimSuffix(spec.ArchiveTemplate, ".zip")
	archiveName = strings.ReplaceAll(archiveName, spec.Project+"_", "{{ .ProjectName }}_")
	archiveName = strings.NewReplacer(
		"${version}", "{{ .Version }}",
		"${os}", "{{ .Os }}",
		"${arch}", "{{ .Arch }}",
	).Replace(archiveName)
	if !strings.Contains(content, `name_template: "`+archiveName+`"`) {
		t.Errorf(".goreleaser.yml does not contain archive template %q", archiveName)
	}

	checksumName := strings.ReplaceAll(spec.ChecksumTemplate, spec.Project+"_", "{{ .ProjectName }}_")
	checksumName = strings.ReplaceAll(checksumName, "${version}", "{{ .Version }}")
	if !strings.Contains(content, `name_template: "`+checksumName+`"`) {
		t.Errorf(".goreleaser.yml does not contain checksum template %q", checksumName)
	}
	if !strings.Contains(content, "project_name: "+spec.Project) {
		t.Errorf(".goreleaser.yml does not set project_name to %q", spec.Project)
	}

	wantOS := []string{}
	wantArch := []string{}
	for _, platform := range spec.Platforms {
		wantOS = append(wantOS, platform.OS)
		wantArch = append(wantArch, platform.Arch)
	}
	gotOS := yamlListAfterKey(t, content, "goos")
	gotArch := yamlListAfterKey(t, content, "goarch")
	if !sameStringSet(gotOS, wantOS) {
		t.Errorf(".goreleaser.yml goos = %v, want %v", gotOS, wantOS)
	}
	if !sameStringSet(gotArch, wantArch) {
		t.Errorf(".goreleaser.yml goarch = %v, want %v", gotArch, wantArch)
	}
}

func TestSemanticReleaseAssetsCoverReleaseManifest(t *testing.T) {
	spec := release.Spec()
	data, err := os.ReadFile(".releaserc.json")
	if err != nil {
		t.Fatalf("read .releaserc.json: %v", err)
	}
	var config struct {
		Plugins []json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse .releaserc.json: %v", err)
	}
	patterns := []string{}
	for _, raw := range config.Plugins {
		var pair []json.RawMessage
		if err := json.Unmarshal(raw, &pair); err != nil || len(pair) != 2 {
			continue
		}
		var pluginName string
		if err := json.Unmarshal(pair[0], &pluginName); err != nil || pluginName != "@semantic-release/github" {
			continue
		}
		var options struct {
			Assets []struct {
				Path string `json:"path"`
			} `json:"assets"`
		}
		if err := json.Unmarshal(pair[1], &options); err != nil {
			t.Fatalf("parse @semantic-release/github options: %v", err)
		}
		for _, asset := range options.Assets {
			patterns = append(patterns, asset.Path)
		}
	}
	if len(patterns) == 0 {
		t.Fatal(".releaserc.json has no @semantic-release/github assets")
	}

	exampleVersion := "0.1.0"
	expectedAssets := []string{
		"dist/" + spec.SigningKeyAsset,
		"dist/" + spec.FormulaAsset,
		"scripts/install.sh",
		"scripts/install.ps1",
		"dist/" + spec.ChecksumName(exampleVersion),
		"dist/" + spec.SignatureName(exampleVersion),
	}
	for _, platform := range spec.Platforms {
		expectedAssets = append(expectedAssets, "dist/"+spec.ArchiveName(exampleVersion, platform))
	}
	for _, asset := range expectedAssets {
		matched := false
		for _, pattern := range patterns {
			if ok, err := path.Match(pattern, asset); err == nil && ok {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("no @semantic-release/github asset pattern matches %q (patterns: %v)", asset, patterns)
		}
	}
}

func TestWorkflowsUseReleaseManifest(t *testing.T) {
	spec := release.Spec()
	releaseWorkflow, err := os.ReadFile(filepath.Join(".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	releaseContent := string(releaseWorkflow)
	for _, asset := range []string{
		spec.SigningKeyAsset,
		spec.FormulaAsset,
		spec.ChecksumName("0.1.0"),
		spec.SignatureName("0.1.0"),
	} {
		if !strings.Contains(releaseContent, asset) && !strings.Contains(releaseContent, strings.ReplaceAll(asset, "0.1.0", "*")) {
			t.Errorf("release.yml does not reference release asset %q", asset)
		}
	}

	ciWorkflow, err := os.ReadFile(filepath.Join(".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	ciContent := string(ciWorkflow)
	if !strings.Contains(ciContent, "goos: [darwin, linux, windows]") {
		t.Errorf("ci.yml cross-build matrix does not list the manifest operating systems")
	}
	if !strings.Contains(ciContent, "goarch: [amd64, arm64]") {
		t.Errorf("ci.yml cross-build matrix does not list the manifest architectures")
	}
}
