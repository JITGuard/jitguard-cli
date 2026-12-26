# JIT Guard CLI

`jitguard` lets engineers request, extend, end and approve temporary access
from the terminal — including over SSH, on headless Linux and from scripts.
This repository is the CLI's own Go module and release pipeline; it consumes
the versioned public CLI API at `/api/v1/cli/...` (ADR-0039).

## Quick start

Install the CLI with Homebrew (macOS and Linux):

```sh
brew install JITGuard/tap/jitguard
```

Or download, inspect and run the verified installer for your platform — see
[Install](#install). Then sign in:

```sh
jitguard login
```

`jitguard login` prints a short code and phrase. Confirm it in Slack with
`/jit enroll <code>` after checking the phrase; the CLI stores a revocable CLI
session.

## Install

Released versions publish static binaries for macOS, Linux and Windows on
`amd64` and `arm64`. Each GitHub Release contains:

- `jitguard_<version>_<os>_<arch>.zip` — the binary (`jitguard` or `jitguard.exe`)
- `jitguard_<version>_SHA256SUMS` — SHA-256 checksums for every archive
- `jitguard_<version>_SHA256SUMS.sig` — detached GPG signature over `SHA256SUMS`
- `jitguard-cli-signing-key.asc` — the public release signing key
- `jitguard.rb` — the rendered Homebrew formula for that release
- `install.sh` and `install.ps1` — the installers described below

Apple notarisation and Windows Authenticode signing are not part of this
release. The installers verify the release checksum and GPG signature; they do
not claim OS-level code signing.

### Homebrew (macOS and Linux)

The tap is [`JITGuard/homebrew-tap`](https://github.com/JITGuard/homebrew-tap)
(short tap name `JITGuard/tap`):

```sh
brew install JITGuard/tap/jitguard
# or
brew tap JITGuard/tap
brew install jitguard
```

Upgrade with `brew upgrade jitguard`. The formula installs the released
`jitguard` binary for macOS or Linux on `amd64` or `arm64`; prereleases on the
`next` branch are not published to the tap. On Homebrew versions that require
trusting third-party taps, run `brew trust JITGuard/tap` after tapping and
before installing.

### Bash installer (macOS and Linux)

Requires `curl`, `gpg`, `unzip` and `sha256sum` or `shasum`. The installer
detects the OS and architecture, downloads the matching archive, `SHA256SUMS`,
the signature and signing key from GitHub Releases, verifies the signature and
checksum, and only then installs `jitguard`. It installs to
`$HOME/.local/bin` for normal users or `/usr/local/bin` when run as root
(override with `--dir` or `JITGUARD_INSTALL_DIR`) and adds that directory to
the profile for your shell if it is not already on `PATH` (for example
`~/.zprofile` for zsh, `~/.profile`/`~/.bashrc` for bash, or
`~/.config/fish/config.fish` for fish) and reports the exact profile it
updated. Use `--version` to pin a release.

Do not pipe an unverified script into a shell. Download the installer, inspect
it, then run it:

```sh
curl -fsSLo install.sh https://raw.githubusercontent.com/JITGuard/jitguard-cli/v0.1.0/scripts/install.sh
less install.sh
bash install.sh --version v0.1.0
```

You can also download `install.sh` from the GitHub Release page alongside the
archives. The installer fails closed on any missing asset, signature mismatch,
fingerprint mismatch (when pinned), or checksum mismatch.

Environment options: `JITGUARD_INSTALL_VERSION`, `JITGUARD_INSTALL_DIR`,
`JITGUARD_INSTALL_NO_PATH_UPDATE=1` (do not edit shell profiles),
`JITGUARD_INSTALL_SIGNING_FINGERPRINT` (pin the expected GPG fingerprint),
and `JITGUARD_INSTALL_BASE_URL` (mirror/test override).

### PowerShell installer (Windows)

Requires PowerShell 5.1 or newer and GnuPG (`gpg`) on `PATH` (for example from
Git for Windows or Gpg4win). The installer detects the OS and architecture,
downloads the matching archive, `SHA256SUMS`, the signature and signing key,
verifies the GPG signature and SHA-256 checksum, and only then installs
`jitguard.exe` to `%LOCALAPPDATA%\JITGuard\bin` and adds that directory to the
user `PATH` while preserving the registry value kind of existing entries. On
macOS and Linux it updates the user's shell profile (`~/.zprofile` for zsh and
`~/.profile`/`~/.bashrc` for bash). Use `-InstallDir` or
`JITGUARD_INSTALL_DIR` to override the location.

Download, inspect, then run:

```powershell
Invoke-WebRequest -Uri https://raw.githubusercontent.com/JITGuard/jitguard-cli/v0.1.0/scripts/install.ps1 -OutFile install.ps1
Get-Content .\install.ps1
pwsh -File .\install.ps1 -Version v0.1.0
```

Parameters: `-Version`, `-InstallDir`, `-SigningFingerprint` (pin the expected
GPG fingerprint), `-BaseUrl` (mirror/test override) and `-NoPathUpdate`.

### Manual download and verification

Prefer the installer, or verify a manual download yourself:

```sh
gpg --import jitguard-cli-signing-key.asc
gpg --verify jitguard_0.1.0_SHA256SUMS.sig jitguard_0.1.0_SHA256SUMS
grep "  jitguard_0.1.0_linux_amd64.zip$" jitguard_0.1.0_SHA256SUMS | sha256sum -c -
unzip jitguard_0.1.0_linux_amd64.zip jitguard
```

GitHub also records build provenance attestations for release assets, which
you can check with the GitHub CLI:

```sh
gh attestation verify jitguard_0.1.0_linux_amd64.zip --repo JITGuard/jitguard-cli
```

### Build from source

Build from source with Go 1.26 or newer (see `go.mod`):

```sh
go build ./...
# or install the binary into $GOBIN
go install github.com/JITGuard/jitguard-cli@latest
```

Source builds report the fallback version (`0.1.0` for the first release) and
should be upgraded with `go install ...@latest` or a released package.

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
- `--reason` is optional in the shorthand and prefills the TUI reason step,
  including for a bare `jitguard --reason ...` invocation.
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

## Shell completion

Generate and install dynamic completion for bash, zsh, fish or PowerShell.

### bash

The generated script is self-contained and works with any bash, including the
macOS default bash 3.2, without bash-completion. Add this line to `~/.bashrc`
(and `~/.bash_profile` for login shells on macOS):

```sh
eval "$(jitguard completion bash)"
```

If bash-completion is installed, you can instead save it under its completions
directory:

```sh
mkdir -p ~/.local/share/bash-completion/completions
jitguard completion bash > ~/.local/share/bash-completion/completions/jitguard
```

### zsh

Create a completion directory on `$fpath` (or choose one you can write to) and
write the function there before `compinit` runs:

```sh
mkdir -p ~/.zsh/completions
jitguard completion zsh > ~/.zsh/completions/_jitguard
```

Then in `~/.zshrc`:

```sh
fpath=(~/.zsh/completions $fpath)
autoload -Uz compinit && compinit
```

Alternatively, after `compinit` in `~/.zshrc`:

```sh
eval "$(jitguard completion zsh)"
```

### fish

```fish
mkdir -p ~/.config/fish/completions
jitguard completion fish > ~/.config/fish/completions/jitguard.fish
```

If `XDG_CONFIG_HOME` is set, the completions directory is
`$XDG_CONFIG_HOME/fish/completions`; you can also load it directly from
`~/.config/fish/config.fish` with `jitguard completion fish | source`.

### PowerShell

PowerShell completion requires PowerShell 6 or later (`pwsh`). Windows
PowerShell 5.1 (`powershell.exe`) has no native argument completer support;
loading the script there prints a warning explaining the requirement and does
not register completion. Create the profile directory and file if needed, then
append the loader line to `$PROFILE`:

```powershell
$profileDir = Split-Path -Parent $PROFILE
if (-not (Test-Path -Path $profileDir)) {
    New-Item -ItemType Directory -Path $profileDir -Force | Out-Null
}
if (-not (Test-Path -Path $PROFILE)) {
    New-Item -ItemType File -Path $PROFILE -Force | Out-Null
}
Add-Content -Path $PROFILE -Value 'jitguard completion powershell | Out-String | Invoke-Expression'
. $PROFILE
```

The scripts complete subcommands (including `completion <shell>` and
`help <command>`), flags, and the positional request form — both
`jitguard request <account> <permission-set> <hours>` and the shorthand
`jitguard <account> <permission-set> <hours>`:

1. The first positional completes eligible account IDs and names from
   `GET /api/v1/cli/request-options`.
2. The second completes permission-set ARNs and names for the selected account,
   resolved the same way as `jitguard request` (exact ID/name or unique prefix).
3. The third completes a fixed list of common durations (`5m`, `30m`, `2h`, ...
   up to `48h`) that fit within the selected pair's `maxDurationSeconds`; every
   suggestion is a valid `request` duration input.

Candidate logic lives in Go behind the hidden `jitguard __complete` command so
the logic stays in sync across all four shells. Request options are cached
locally for 60 seconds per API endpoint and caller (CLI session) in user-only
files under the user cache directory (`jitguard-cli/completion-options/`).
Completion uses the endpoint from a typed `--endpoint` flag, then
`JITGUARD_ENDPOINT`, then the production origin. If you are not logged in,
offline, or the API returns any error, completion fails silently with no
candidates and no error text in the shell buffer; the generated scripts also
discard stderr. A fresh cache keeps working offline, while an expired cache is
not reused after a failed refresh.

## Extend, end and approve

Act on your own active Promotions and decide approval requests:

```sh
# Extend an active Promotion by an additional duration (2, 1.5, 2h, 90m, 1h30m)
jitguard extend <promotionId> 2h
jitguard extend 2h                  # pick one of your active Promotions interactively

# End an active Promotion early
jitguard end <promotionId>
jitguard end                        # pick interactively

# Review pending approval requests where you are an approver
jitguard approvals
jitguard approve <approvalId>
jitguard deny <approvalId>
```

When no `promotionId` is given (or `extend` is missing its duration), the
command prompts on the terminal; without a TTY, pass the arguments explicitly
or the command prints usage and exits `2`. `extend` accepts the additional
duration as hours (`2`, `1.5`) or with a unit (`2h`, `90m`, `45s`, `1h30m`).
Every action prints the accepted result and what happens next: the engine
applies extensions, endings and approval decisions asynchronously, so confirm
the outcome in Slack or the console (or run `jitguard approvals` to review
remaining pending approvals).

Mutating actions send a fresh `Idempotency-Key` per logical submission and
retry transport failures (including timeouts), any `503` and
`409 idempotency_in_progress`, up to four attempts, with the same key and
identical body bytes, honouring `Retry-After` when present. Engine refusals
(`not_owner`, `promotion_not_found`, `promotion_not_active`, `duration_exceeded`,
`approval_not_found`, `not_approver`, `approval_not_pending`,
`idempotency_conflict`) and other API failures are printed to stderr with a
non-zero exit code. `--json` writes one machine-readable JSON object to stdout
for each command (approvals use an `approvals` array with the pending requests).

## Sign out and manage devices

List your own enrolled CLI sessions and revoke a device you no longer use:

```sh
jitguard devices
jitguard devices --json
jitguard devices revoke <session-id>
```

`jitguard devices` shows each session's device label, platform, CLI version,
created and last-used times, status and whether it is the current session.
`--json` returns the same fields as `{"sessions": [...]}` with the API field
names. `jitguard devices revoke <session-id>` revokes one of your own sessions;
revoking the current session also clears the credentials stored on this device.
Unknown or unauthorised session ids fail clearly with a non-zero exit code.

Sign out of the current session and clear local credentials:

```sh
jitguard logout
```

`jitguard logout` revokes the current CLI session on the server and clears local
credentials. It is graceful when no session is stored or the stored session is
already expired or revoked. If the server is unreachable or errors, local
credentials are still cleared and the CLI warns on stderr that server-side
revocation could not be confirmed, telling you to revoke the device from Slack
(`/jit devices`) or the JITGuard console.

Authenticated commands (`devices`, `devices revoke`) print a clear re-login
instruction and exit non-zero when there is no stored session, or when the
stored session has expired or been revoked and cannot be refreshed. Access
tokens are refreshed automatically on an authentication rejection (HTTP 401 or
403) and the request is retried once.

## Compatibility

Every request sends `User-Agent: jitguard-cli/<version>` and
`X-JitGuard-CLI-Version: <version>`. Every response's
`X-JitGuard-CLI-Latest-Version` header triggers a one-time warning on stderr
when a newer CLI exists, without touching stdout. If the server refuses the
CLI with HTTP 426, the CLI prints the minimum supported version and upgrade
instruction and exits with code `4`.

The server-side minimum and latest supported CLI versions for the first
release are both `0.1.0` (the auth domain's `cli_latest_version` and
`cli_minimum_version` Terraform defaults). Upgrading or raising that floor is
described in [docs/RELEASING.md](docs/RELEASING.md).

## Scripting

`--json` writes machine-readable JSON to stdout, keeping warnings and errors on
stderr so stdout stays clean. `login` and `logout` emit newline-delimited
events (`logged_in`, `logged_out`), `devices` writes `{"sessions": [...]}` and
`devices revoke` emits a `session_revoked` event; `watch` writes one JSON
request view per changed view; request commands write one outcome object.

| Exit code | Meaning |
|-----------|---------|
| `0` | Success |
| `1` | Command failed (network error, denial, expiry, storage failure) |
| `2` | Usage or configuration error |
| `3` | Pending (request submitted and still awaiting an approval/decision) |
| `4` | Upgrade required (server returned HTTP 426) |
| `130` | Interrupted (Ctrl-C / SIGTERM) |

Commands currently available: `login`, `request` (and the positional
shorthand), `logout`, `devices`, `status`, `show`, `watch`, `history`,
`extend`, `end`, `approvals`, `approve`, `deny`, `completion`, `version` and
`help`. Remaining commands ship in follow-up tickets on the same shared client,
endpoint, output, exit-code and credential-store plumbing.

Flags may appear before or after positional arguments (for example
`jitguard show AR#... --json`).

## Releasing

Releases run from `.github/workflows/release.yml` on `main` (stable) and `next`
(prerelease), gated behind the `RELEASES_ENABLED` repository variable.
semantic-release decides the version from Conventional Commits and creates the
GitHub Release as a draft; GoReleaser builds static binaries, checksums and
signs the checksums with the prod-only SSM signing parameter
`/jitguard/prod/jitguard-cli/gpg-signing-key` via the shared GitHub Actions to
github-actions to DeploymentRole chain. The first release is pinned to
`0.1.0` to match the server's default minimum and latest CLI versions.

The workflow uploads the archives, `SHA256SUMS`, signature, public signing key,
rendered Homebrew formula and installers, attests build provenance, and — when
`HOMEBREW_TAP_ENABLED` is set — publishes the formula to
`JITGuard/homebrew-tap`. After publishing, the `verify-release` job downloads
those release assets, verifies the signature and archive checksums, and runs
the released `install.sh` in a fresh pinned Ubuntu container to execute
`jitguard version --json`. A manual `goreleaser release` must set
`GORELEASER_CURRENT_TAG` to the semantic-release tag because GoReleaser's own
tag detection can pick a prerelease when stable and prerelease tags share a
commit.

See [docs/RELEASING.md](docs/RELEASING.md) for prerequisites (including
creating the Homebrew tap repository and token), the server version-pinning
procedure, and verification commands. CI validates `.releaserc.json`, tests
the release plugin and installer scripts, runs `goreleaser check`, exercises
the PowerShell installer on Windows, installs the bash installer in a fresh
pinned container against a fixture release, exercises the Homebrew formula on
macOS and Linux, and scans the checked-out tree with gitleaks.

## Development

```sh
go test ./...
go vet ./...
gofmt -l .
```

CI runs formatting, vet, build, tests and cross-platform snapshot builds for
`darwin`, `linux` and `windows` on `amd64` and `arm64`, installer tests,
Homebrew formula installs, release config checks, plus secret scanning.
