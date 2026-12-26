# Releasing `jitguard`

Releases are drafted and published from `.github/workflows/release.yml` on
`main` (stable) and `next` (prerelease). The workflow is gated by the
`RELEASES_ENABLED` repository variable.

## First release and server version pinning

The first release is `v0.1.0`. semantic-release normally starts a repository at
`1.0.0`, so `scripts/semantic-release-initial-version.mjs` pins the first
release on each branch to `0.1.0` (stable) or `0.1.0-next.1` (prerelease);
subsequent releases are derived from the created tags. The CLI's build-time
fallback version in `main.go` and `internal/api.DefaultVersion` is also
`0.1.0`.

The monorepo's deployed CLI compatibility defaults already match this first
release:

- `domains/auth/infrastructure/variables.tf`: `cli_latest_version = "0.1.0"`
  and `cli_minimum_version = "0.1.0"` (wired into the auth Lambdas, the
  integrations CLI provider and the CloudFront edge response headers).
- `packages/response/cli-version.mjs`: `FIRST_RELEASED_CLI_VERSION = '0.1.0'`
  and `DEFAULT_CLI_LATEST_VERSION` / `DEFAULT_CLI_MINIMUM_VERSION`.
- `domains/auth/docs/domain.md`: documents both defaults.

No monorepo change is required for the first release. Every CLI API response
advertises `X-JitGuard-CLI-Latest-Version: 0.1.0` and
`X-JitGuard-CLI-Minimum-Version: 0.1.0`, matching the released binary.

Procedure for later releases in the monorepo (outside this repository):

1. **Advertise a new latest version**: after publishing a CLI release, update
   the auth `cli_latest_version` Terraform value (variable default or the
   environment's tfvars if overridden) to the new version and deploy auth and
   downstream `web`/`integrations` consumers. Clients then warn on stderr when
   behind without blocking.
2. **Raise the minimum supported version**: only after `User-Agent` telemetry
   shows adoption, raise `cli_minimum_version` in the same auth Terraform
   configuration, update the monorepo docs/tests that pin `0.1.0`, and deploy.
   Clients below the new floor receive HTTP 426 with upgrade instructions.
3. Keep the CLI repository's fallback version (`main.go`, `internal/api`)
   aligned with the released version when the minimum floor is raised, so
   `go install ...@latest` source builds are not refused.

## Prerequisites

- **Signing key**: populate `/jitguard/prod/jitguard-cli/gpg-signing-key` in
  prod SSM with the JSON object described in the monorepo runbook
  `docs/runbooks/cli-release-signing-key.md`. The workflow refuses an empty or
  `placeholder` value.
- **Repository settings**: enable the `release` environment and set
  `vars.RELEASES_ENABLED=true` when the signing key is ready. The workflow uses
  the GitHub Actions → `github-actions` → prod `DeploymentRole` OIDC chain to
  read the key.
- **Homebrew tap** (required only to publish the formula): create the public
  repository `JITGuard/homebrew-tap` (the tap name is `JITGuard/tap`;
  `brew install JITGuard/tap/jitguard`). Create a fine-grained PAT with
  `Contents: Read and write` on that repository, add it as the repository
  secret `HOMEBREW_TAP_GITHUB_TOKEN`, and set
  `vars.HOMEBREW_TAP_ENABLED=true`. The workflow's publish step uses
  `scripts/publish-homebrew.sh` to commit `Formula/jitguard.rb` to the tap.
  Until the variable is set, the release workflow leaves the tap untouched;
  prereleases are never pushed to the tap. The tap repository must be created
  by a maintainer outside this repository.

## Release pipeline

1. **semantic-release** analyses Conventional Commits, creates the `vX.Y.Z`
   tag and runs `scripts/publish-release.sh` as its publish command.
2. **GoReleaser** (`goreleaser release --clean --skip=publish` with
   `GORELEASER_CURRENT_TAG=vX.Y.Z`) builds stripped, static
   (`CGO_ENABLED=0`, `-trimpath`) binaries for `darwin`, `linux` and `windows`
   on `amd64` and `arm64`, archives them as
   `jitguard_<version>_<os>_<arch>.zip`, writes
   `jitguard_<version>_SHA256SUMS`, and signs the checksum file with the SSM
   GPG key to `jitguard_<version>_SHA256SUMS.sig`.
3. `scripts/publish-release.sh` verifies the generated signature against
   `GPG_FINGERPRINT` (fail closed unless exactly one `VALIDSIG` matches),
   exports the public key to `dist/jitguard-cli-signing-key.asc` and renders
   the tap formula to `dist/jitguard.rb` from `SHA256SUMS` using
   `cmd/homebrew-formula` (`internal/homebrew`).
4. **@semantic-release/github** publishes the GitHub Release and uploads the
   six archives, `SHA256SUMS`, `.sig`, public key, formula and both installer
   scripts (`install.sh`, `install.ps1`).
5. **GitHub artifact provenance**: `actions/attest-build-provenance` creates
   build provenance attestations for the release assets.
6. **Homebrew tap** (when `HOMEBREW_TAP_ENABLED` is `true`):
   `scripts/publish-homebrew.sh` commits `Formula/jitguard.rb` to
   `JITGuard/homebrew-tap` on stable releases.
7. **Post-release verification** (`.github/workflows/release.yml`
   `verify-release` job): downloads every published release asset with `gh
   release download`, verifies the GPG signature and archive checksums with
   `scripts/verify-release-assets.sh`, then starts a fresh Ubuntu 24.04
   container (pinned image digest) and runs the published `install.sh` from
   that release, asserting `jitguard version --json` reports the released
   version.

The release workflow shreds the temporary private key and passphrase files in
an `always()` step. The `JITGuard/homebrew-tap` repository,
`HOMEBREW_TAP_GITHUB_TOKEN` secret and `HOMEBREW_TAP_ENABLED` variable remain
maintainer-created external prerequisites; until they exist, the release
pipeline skips only the tap publish step.

## Verification

Run the standard checks (CI runs formatting, vet, build and tests on every
pull request):

```sh
gofmt -l .
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
```

Installer and distribution checks:

```sh
# Bash and PowerShell installers against a local fake release server with a real
# temporary GPG key and compiled fixture binary (PowerShell runs when pwsh or
# powershell exists; the Windows CI job installs pinned GnuPG and runs the
# PowerShell installer tests).
go test . -run 'TestInstaller(Bash|PowerShell)' -count=1 -v

# Bash installer in a fresh pinned Ubuntu container against a local fixture
# release; CI runs this in the installer-container job.
JITGUARD_TEST_INSTALLER_CONTAINER=1 go test . -run TestInstallerBashInFreshContainer -count=1 -v

# Release asset verification, publish script and signature binding tests.
go test . -run 'TestVerifyReleaseAssets|TestReleaseCommon|TestPublishHomebrewScript' -count=1 -v

# Render and install the Homebrew formula with Homebrew (CI runs this on macOS
# and Linux; requires brew on PATH).
JITGUARD_TEST_HOMEBREW=1 go test . -run TestHomebrewFormulaInstalls -count=1 -v

# Release config and snapshot artifacts.
goreleaser check
goreleaser release --snapshot --clean --skip=sign

# Release tooling scripts and initial-version plugin tests.
npm ci --ignore-scripts
npm test
bash -n scripts/install.sh scripts/publish-release.sh scripts/publish-homebrew.sh scripts/release-common.sh scripts/verify-release-assets.sh
```

To validate GPG signing locally without publishing, import a temporary test key
and run a snapshot with `GPG_FINGERPRINT` and `GPG_PASSPHRASE_FILE` set, then:

```sh
gpg --verify dist/jitguard_<version>_SHA256SUMS.sig dist/jitguard_<version>_SHA256SUMS
```

To verify published release assets or install in a fresh Linux container:

```sh
# Download and verify the actual release assets (signature, checksums, all archives).
gh release download v0.1.0 --repo JITGuard/jitguard-cli --dir /tmp/jitguard-release
bash scripts/verify-release-assets.sh v0.1.0 /tmp/jitguard-release

# Or install the released installer in a fresh pinned Ubuntu container.
docker run --rm \
  ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09 \
  bash -euxo pipefail -c '
    apt-get update -qq
    apt-get install -y -qq --no-install-recommends ca-certificates curl gnupg unzip >/dev/null
    curl -fsSLo /tmp/install.sh https://raw.githubusercontent.com/JITGuard/jitguard-cli/v0.1.0/scripts/install.sh
    bash /tmp/install.sh --version v0.1.0
    jitguard version --json
  '

# Attestation verification for a downloaded archive.
gh attestation verify jitguard_0.1.0_linux_amd64.zip --repo JITGuard/jitguard-cli
```

When the tap is published, `brew install JITGuard/tap/jitguard` installs the
formula on macOS or Linux and `brew test jitguard` runs the formula's version
smoke test.
