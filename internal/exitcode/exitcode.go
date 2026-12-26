// Package exitcode defines the stable process exit codes shared by every
// jitguard command. Scripts and agents rely on these values.
package exitcode

const (
	// OK means the command completed successfully.
	OK = 0
	// Error means the command failed (API error, denial, expiry, storage
	// failure, and similar).
	Error = 1
	// Usage means the invocation or its flags were invalid.
	Usage = 2
	// Pending means the action was accepted but is still awaiting a human
	// decision. Commands that submit asynchronous requests return this so
	// automation can distinguish "waiting" from failure.
	Pending = 3
	// UpgradeRequired means the server refused this CLI version with HTTP 426
	// and the CLI must be upgraded.
	UpgradeRequired = 4
	// Interrupted means the command was cancelled (Ctrl-C/SIGTERM): 128+SIGINT.
	Interrupted = 130
)
