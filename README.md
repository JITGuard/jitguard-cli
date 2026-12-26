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

## See your access

```sh
jitguard status
jitguard show AR#01J8ZINTERACTION00000001
jitguard watch AR#01J8ZINTERACTION00000001
jitguard history [--all]
```

- `status` lists your Access requests waiting on approval (id, account,
  permission set, waiting since, approval expiry and "waiting on approval")
  followed by your active Promotions (account, permission set, remaining time
  and expiry). The pending approval expiry comes from `approvalExpiresAt` (the
  linked pending Approval record's own expiry); when the server omits it the
  CLI shows `unknown`.
- `show <id>` prints one Access request across its lifecycle with the same
  `accessRequestId`: checking, pending approval, approved, granted, or ended,
  including the approval expiry while pending approval (or `unknown` when not
  yet reported), Promotion status, expiry and reason code when terminal.
- `watch <id>` long-polls `GET /api/v1/cli/requests/{accessRequestId}` with
  `waitSeconds=20` until a terminal display state, printing a view only when
  the state or detail changes (and re-issuing the wait when it elapses on an
  unchanged or intermediate view). Ctrl-C stops watching immediately without
  cancelling or mutating the request and exits with the conventional interrupt
  code `130`.
- `history` lists terminal outcomes newest first — denied, rejected, expired
  and failed Access requests plus ended (completed or cancelled) Promotions —
  with reason codes. It follows server pagination (`nextCursor`) to show the
  recent terminal outcomes; `history --all` fetches every page.

All four commands support `--json` on stdout while warnings and errors stay on
stderr: `status` returns `{"pendingRequests":[],"activePromotions":[]}`,
`show` returns the request detail, `watch` writes one JSON request view per
changed view, and `history` returns `{"items":[],"nextCursor":null}`. Unknown
or foreign ids print a generic `access request <id> was not found` error and
exit code `1`.

## Compatibility

Every request sends `User-Agent: jitguard-cli/<version>` and
`X-JitGuard-CLI-Version: <version>`. Every response's
`X-JitGuard-CLI-Latest-Version` header triggers a one-time warning on stderr
when a newer CLI exists, without touching stdout. If the server refuses the
CLI with HTTP 426, the CLI prints the minimum supported version and upgrade
instruction and exits with code `4`.

## Scripting

`--json` writes machine-readable JSON to stdout (newline-delimited events for
`login`, newline-delimited request views for `watch`), keeping warnings and
errors on stderr so stdout stays clean.

| Exit code | Meaning |
|-----------|---------|
| `0` | Success |
| `1` | Command failed (network error, denial, expiry, storage failure) |
| `2` | Usage or configuration error |
| `3` | Pending (reserved for asynchronous request commands) |
| `4` | Upgrade required (server returned HTTP 426) |
| `130` | Interrupted (Ctrl-C / SIGTERM) |

Commands currently available: `login`, `status`, `show`, `watch`, `history`,
`version` and `help`. Request, extend/end, approval and device-management
commands ship in follow-up tickets on the same shared client, endpoint, output,
exit-code and credential-store plumbing.

Flags may appear before or after positional arguments (for example
`jitguard show AR#... --json`).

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
