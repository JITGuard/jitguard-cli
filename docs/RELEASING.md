# Releasing `jitguard`

Releases are published from `.github/workflows/release.yml` on `main` (stable)
and `next` (prerelease). The workflow is gated by the `RELEASES_ENABLED`
repository variable.

## First release and server version pinning

The first release is `v0.1.0`. semantic-release normally starts an untagged
repository at `1.0.0`, so the release workflow creates and pushes a baseline
`v0.0.0` tag on the initial commit when no `v[0-9]*` tag exists. The first
conventional release is then a minor bump to `0.1.0` (or `0.1.0-next.1` on the
`next` prerelease branch); subsequent releases are derived from created tags.
The `verifyRelease` guard in `scripts/semantic-release-initial-version.mjs`
refuses a first release that still resolves to `1.0.0` if the baseline tag is
missing. The CLI's build-time fallback version in `main.go` and
`internal/api.DefaultVersion` is also `0.1.0`.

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

- **Repository settings**: enable the `release` environment and set
  `vars.RELEASES_ENABLED=true` when ready to publish. No signing key, AWS role
  or package-manager token is needed.
- **Deferred distribution features**: release signatures/GPG signing keys,
  build provenance attestations, a Homebrew tap and OS code-signing/notarisation
  (Apple notarisation, Windows Authenticode) are intentionally deferred.
  Installation is via the checksum-verified bash installer from GitHub Releases,
  plus the PowerShell installer on Windows.

## Release pipeline

1. **semantic-release** analyses Conventional Commits, creates the `vX.Y.Z`
   tag and runs `scripts/publish-release.sh` as its publish command.
2. **GoReleaser** (`goreleaser release --clean --skip=publish` with
   `GORELEASER_CURRENT_TAG=vX.Y.Z`) builds stripped, static
   (`CGO_ENABLED=0`, `-trimpath`) binaries for `darwin`, `linux` and `windows`
   on `amd64` and `arm64`, archives them as
   `jitguard_<version>_<os>_<arch>.zip`, and writes
   `jitguard_<version>_SHA256SUMS`.
3. `scripts/publish-release.sh` checks the generated `SHA256SUMS` file exists
   and records the release tag for the workflow.
4. **@semantic-release/github** publishes the GitHub Release and uploads the
   six archives, `SHA256SUMS` and both installer scripts (`install.sh`,
   `install.ps1`).
5. **Post-release verification** (`.github/workflows/release.yml`
   `verify-release` job): downloads every published release asset with `gh
   release download`, verifies the archive checksums with
   `scripts/verify-release-assets.sh`, then starts a fresh Ubuntu 24.04
   container (pinned image digest) and runs the published `install.sh` from
   that release, asserting `jitguard version --json` reports the released
   version.

A manual `goreleaser release` must set `GORELEASER_CURRENT_TAG` to the
semantic-release tag because GoReleaser's own tag detection can pick a
prerelease when stable and prerelease tags share a commit.

## Verification

Run the standard checks (CI runs formatting, vet, build and tests on every pull
request):

```sh
gofmt -l .
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
```

Installer and distribution checks:

```sh
# Bash and PowerShell installers against a local fake release server with a
# compiled fixture binary (PowerShell runs when pwsh or powershell exists; the
# Windows CI job runs the PowerShell installer tests too).
go test . -run 'TestInstaller(Bash|PowerShell)' -count=1 -v

# Bash installer in a fresh pinned Ubuntu container against a local fixture
# release; CI runs this in the installer-container job.
JITGUARD_TEST_INSTALLER_CONTAINER=1 go test . -run TestInstallerBashInFreshContainer -count=1 -v

# Release asset verification, manifest/template guards and release config.
go test . -run 'TestVerifyReleaseAssets|TestInstallerScriptsUseReleaseManifestTemplates|TestGoReleaserConfig|TestSemanticReleaseAssets|TestWorkflowsMatch' -count=1 -v
go test ./internal/release -count=1 -v

# Release config and snapshot artifacts.
goreleaser check
goreleaser release --snapshot --clean --skip=publish --skip=announce

# Release tooling scripts and initial-version guard tests.
npm ci --ignore-scripts
npm test
bash -n scripts/install.sh scripts/publish-release.sh scripts/release-common.sh scripts/verify-release-assets.sh
```

To verify published release assets or install in a fresh Linux container:

```sh
# Download and verify the actual release assets (checksums and all archives).
gh release download v0.1.0 --repo JITGuard/jitguard-cli --dir /tmp/jitguard-release
bash scripts/verify-release-assets.sh v0.1.0 /tmp/jitguard-release

# Or install the released installer in a fresh pinned Ubuntu container.
docker run --rm \
  ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09 \
  sh -eux -c '
    apt-get update -qq
    apt-get install -y -qq --no-install-recommends ca-certificates curl unzip >/dev/null
    curl -fsSL https://github.com/JITGuard/jitguard-cli/releases/download/v0.1.0/install.sh -o /tmp/install.sh
    sh /tmp/install.sh --version v0.1.0
    jitguard version --json
  '
```
