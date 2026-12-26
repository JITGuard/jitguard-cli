package cli

import (
	"encoding/json"
	"fmt"
	"io"
)

// Output renders command output. Human mode writes prose/instructions to
// stdout and warnings/errors to stderr. JSON mode writes machine-readable JSON
// to stdout (NDJSON events for commands like login) while warnings and errors
// stay on stderr, so `--json` stdout is never polluted.
type Output struct {
	out  io.Writer
	err  io.Writer
	json bool
}

// NewOutput builds an Output over stdout and stderr.
func NewOutput(stdout, stderr io.Writer, jsonMode bool) *Output {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	return &Output{out: stdout, err: stderr, json: jsonMode}
}

// IsJSON reports whether machine-readable output is enabled.
func (o *Output) IsJSON() bool { return o.json }

// Stdout returns the writer for machine-readable output.
func (o *Output) Stdout() io.Writer { return o.out }

// Stderr returns the writer for warnings and errors.
func (o *Output) Stderr() io.Writer { return o.err }

// Human writes a human-readable line to stdout, or does nothing in JSON mode.
func (o *Output) Human(format string, args ...any) {
	if o.json {
		return
	}
	fmt.Fprintf(o.out, format, args...)
}

// WriteJSON writes one JSON document to stdout in JSON mode and does nothing
// in human mode.
func (o *Output) WriteJSON(value any) error {
	if !o.json {
		return nil
	}
	encoder := json.NewEncoder(o.out)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

// Event writes a JSON object with an "event" field to stdout in JSON mode and
// does nothing in human mode. It is the NDJSON helper for streaming commands.
func (o *Output) Event(name string, fields map[string]any) error {
	if !o.json {
		return nil
	}
	payload := make(map[string]any, len(fields)+1)
	for key, value := range fields {
		payload[key] = value
	}
	payload["event"] = name
	return o.WriteJSON(payload)
}

// Warnf writes a visible warning to stderr in both human and JSON modes.
func (o *Output) Warnf(format string, args ...any) {
	fmt.Fprintf(o.err, "Warning: "+format+"\n", args...)
}

// Errorf writes an error or diagnostic line to stderr in both modes.
func (o *Output) Errorf(format string, args ...any) {
	fmt.Fprintf(o.err, format+"\n", args...)
}
