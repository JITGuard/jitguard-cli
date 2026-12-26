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
