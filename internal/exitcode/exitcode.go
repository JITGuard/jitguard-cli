// Package exitcode defines the stable process exit codes shared by every jitguard command.
package exitcode

const (
	// OK means the command completed successfully.
	OK = 0
	// Error means the command failed (API error, denial, expiry, storage failure).
	Error = 1
	// Usage means the invocation or its flags were invalid.
	Usage = 2
	// Pending means an asynchronous action is still awaiting a human decision.
	Pending = 3
	// UpgradeRequired means the server refused this CLI version with HTTP 426.
	UpgradeRequired = 4
	// Interrupted means the command was cancelled (Ctrl-C/SIGTERM): 128+SIGINT.
	Interrupted = 130
)
