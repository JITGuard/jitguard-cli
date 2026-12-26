# Security Policy

## Supported versions

Only the latest published CLI version receives security fixes. Upgrade with
the installer from the latest GitHub Release or by downloading it directly.

## Reporting a vulnerability

**Do not open a public issue.** Use GitHub's private vulnerability reporting:
go to this repository's **Security** tab and choose **Report a vulnerability**.
If you cannot use that form, contact the JIT Guard maintainers through the
support channel listed on [jitguard.com](https://jitguard.com) and ask for the
security contact.

Please include:

- the CLI version (`jitguard version`), OS/architecture, and API endpoint,
- a minimal reproduction and the impact you believe is possible.

Never include a live CLI access token, refresh token, API key, AWS credentials
or customer data in a report. If you believe a session token was exposed,
revoke the session from the console, Slack `/jit devices`, or `jitguard logout`
once available, and run `jitguard login` again.

## Scope

This policy covers the `jitguard` binary and the code in this repository. The
JIT Guard service, API Gateway and customer AWS accounts are covered by the
JIT Guard platform security programme.
