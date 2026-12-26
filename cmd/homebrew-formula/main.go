// Command homebrew-formula renders the Homebrew tap formula from release checksums.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/JITGuard/jitguard-cli/internal/homebrew"
)

func main() {
	version := flag.String("version", "", "release version without the v prefix")
	checksumsPath := flag.String("checksums", "", "path to the release SHA256SUMS file")
	outputPath := flag.String("output", "", "path to write the rendered formula")
	baseURL := flag.String("base-url", homebrew.DefaultReleaseDownloadBaseURL(), "release download base URL")
	flag.Parse()

	if *version == "" || *checksumsPath == "" || *outputPath == "" {
		fmt.Fprintln(os.Stderr, "usage: homebrew-formula -version <version> -checksums <path> -output <path>")
		os.Exit(2)
	}
	checksums, err := os.ReadFile(*checksumsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "homebrew-formula: %v\n", err)
		os.Exit(1)
	}
	formula, err := homebrew.RenderFromChecksums(*version, *baseURL, checksums)
	if err != nil {
		fmt.Fprintf(os.Stderr, "homebrew-formula: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*outputPath, []byte(formula), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "homebrew-formula: %v\n", err)
		os.Exit(1)
	}
}
