# JIT Guard CLI

`jitguard` lets engineers request, extend, end and approve temporary access
from the terminal — including over SSH, on headless Linux and from scripts.
This repository is the CLI's own Go module and release pipeline; it consumes
the versioned public CLI API at `/api/v1/cli/...` (ADR-0039).

## Install

Build from source with Go 1.25.8 or newer:

```sh
go build ./...
# or install the binary into $GOBIN
go install github.com/JITGuard/jitguard-cli@latest
```

Released versions publish static binaries for macOS, Linux and Windows on
`amd64` and `arm64` as GitHub Release archives (`jitguard_<version>_<os>_<arch>.zip`),
with `SHA256SUMS` and a detached signature. Install scripts and a Homebrew tap
follow in the release/distribution work; until then download the archive for
your OS/architecture from GitHub Releases, verify the checksum, and place
`jitguard` (or `jitguard.exe`) on your `PATH`.

## Sign in

```sh
jitguard login
```

The command prints a short code, a phrase and the instruction to run
`/jit enroll <code>` in Slack. Confirm the request in Slack after checking the
phrase; the CLI polls until approval, reports any newer CLI version on stderr,
and stores a CLI session:

- In the OS keychain: macOS Keychain, Windows Credential Manager or Linux
  Secret Service (pure-Go keyring; no cgo).
- Where no keychain is available (headless Linux, containers, SSH), a `0600`
  file (user-only ACL on Windows) at the per-user config directory, with a
  visible warning on stderr.

Credentials are scoped to the resolved API endpoint, so a dev session and a
production session stay separate and a credential stored for one endpoint is
never used against another. The OS keychain is probed first; the fallback file
path is resolved only when falling back.

Tokens are never accepted as command-line flags and never printed or logged.
When a login code expires mid-login, the CLI quietly requests and prints a new
one, up to a bounded number of reissues, before exiting non-zero.

The login flow calls `POST /api/v1/cli/auth/device` and
`POST /api/v1/cli/auth/token` on the production origin
`https://app.jitguard.com`. Point at another environment with `--endpoint` or
`JITGUARD_ENDPOINT`:

```sh
jitguard login --endpoint https://dev.app.jitguard.com
# or
JITGUARD_ENDPOINT=https://dev.app.jitguard.com jitguard login
```

## Request access

Run `jitguard` in a terminal to open the request wizard
(account → permission set → duration → reason). It lists only your eligible
account/permission-set pairs from `GET /api/v1/cli/request-options`, locks
completed steps with an Edit/back action (`esc`), asks for the reason on the
final step, and submits with Enter. Supplying some positionals prefills the
wizard at the remaining step; supplying all three submits without a TUI:

```sh
jitguard <account> <permission-set> <hours>
jitguard request <account> <permission-set> <hours>   # unambiguous long form
```

- The account resolves by exact ID, then case-insensitive exact name, then a
  unique name/ID prefix. Ambiguous matches list the candidate IDs.
- The permission set resolves against your eligible pairs for that account
  (exact ARN, case-insensitive exact name or unique prefix). Ineligible and
  already-active pairs produce distinct errors.
- Durations accept `2`, `2h`, `90m`, `1.5` (and compound/seconds forms) and
  are normalised and checked against the pair's `maxDurationSeconds`.
- `--reason` is optional in the shorthand and prefills the TUI reason step.
- Reserved subcommand names take precedence over the positional shorthand;
  use `jitguard request ...` for accounts named like commands.
- Without a TTY, incomplete input prints usage and exits with code `2` instead
  of opening a wizard.

Submission sends one `Idempotency-Key` per logical request and reuses the same
key and identical JSON body bytes when retrying timeouts, `503 publish_failed`,
`409 idempotency_in_progress` (after `Retry-After`) and rate limits. Then the
CLI briefly observes `GET /api/v1/cli/requests/{accessRequestId}` with
`waitSeconds=1`: `granted` exits `0`, `denied`/`rejected`/`failed`/`expired`
print the outcome and exit `1`, and a still-pending request prints its id with
guidance for `status` and `watch`, exiting with the pending code `3`. A request
accepted by the server whose record is not readable yet (pre-intake `404`) or
cannot be observed after acceptance also falls back to that pending outcome, so
the caller always receives the id and never retries a duplicate submission.
`--json` writes the same fields as one clean JSON document on stdout.

## Compatibility

Every request sends `User-Agent: jitguard-cli/<version>` and
`X-JitGuard-CLI-Version: <version>`. Every response's
`X-JitGuard-CLI-Latest-Version` header triggers a one-time warning on stderr
when a newer CLI exists, without touching stdout. If the server refuses the
CLI with HTTP 426, the CLI prints the minimum supported version and upgrade
instruction and exits with code `4`.

## Scripting

`--json` writes machine-readable JSON to stdout (newline-delimited events for
`login`), keeping warnings and errors on stderr so stdout stays clean.

| Exit code | Meaning |
|-----------|---------|
| `0` | Success |
| `1` | Command failed (network error, denial, expiry, storage failure) |
| `2` | Usage or configuration error |
| `3` | Pending (request submitted and still awaiting an approval/decision) |
| `4` | Upgrade required (server returned HTTP 426) |
| `130` | Interrupted (Ctrl-C / SIGTERM) |

Commands currently available: `login`, `request` (and the positional
shorthand), `version` and `help`. Status, watch, history, extend/end, approval
and device-management commands ship in follow-up tickets on the same shared
client, endpoint, output, exit-code and credential-store plumbing.

## Releasing

Releases run from `.github/workflows/release.yml` on `main` (stable) and `next`
(prerelease), gated behind the `RELEASES_ENABLED` repository variable.
semantic-release decides the version from Conventional Commits and creates the
GitHub Release as a draft; GoReleaser builds, checksums and signs the archives
with the prod-only SSM signing parameter
`/jitguard/prod/jitguard-cli/gpg-signing-key` via the shared GitHub Actions to
github-actions to DeploymentRole chain. A manual `goreleaser release` must set
`GORELEASER_CURRENT_TAG` to the semantic-release tag because GoReleaser's own
tag detection can pick a prerelease when stable and prerelease tags share a
commit. CI validates `.releaserc.json`, runs `goreleaser check`, and scans the
checked-out tree with gitleaks.

## Development

```sh
go test ./...
go vet ./...
gofmt -l .
```

CI runs formatting, vet, build, tests and cross-platform snapshot builds for
`darwin`, `linux` and `windows` on `amd64` and `arm64`, plus secret scanning.
