package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

const completeCommandName = "__complete"

func completionCommand() *Command {
	return &Command{
		Name:    "completion",
		Summary: "Print a shell completion script",
		Usage:   "jitguard completion <bash|zsh|fish|powershell>",
		Description: "Prints a completion script for bash, zsh, fish or PowerShell to stdout.\n" +
			"The script completes subcommands and the request form's account,\n" +
			"permission-set and duration arguments via the hidden `jitguard __complete`\n" +
			"command, which uses GET /api/v1/cli/request-options with a short-lived\n" +
			"local cache and fails silently when unavailable.\n\n" +
			"Install:\n" +
			"  bash:       eval \"$(jitguard completion bash)\" in ~/.bashrc (works without bash-completion)\n" +
			"  zsh:        jitguard completion zsh > ~/.zsh/completions/_jitguard with that directory on $fpath,\n" +
			"              or eval \"$(jitguard completion zsh)\" in ~/.zshrc after compinit\n" +
			"  fish:       jitguard completion fish > ~/.config/fish/completions/jitguard.fish\n" +
			"  powershell: PowerShell 6+ (pwsh) required; add last line to $PROFILE:\n" +
			"              jitguard completion powershell | Out-String | Invoke-Expression\n" +
			"              Windows PowerShell 5.1 is not supported and prints a warning.",
		Run: runCompletionScript,
	}
}

func runCompletionScript(_ context.Context, inv *Invocation) error {
	if len(inv.Args) != 1 {
		return &UsageError{Message: "completion requires exactly one shell name: bash, zsh, fish or powershell"}
	}
	script, ok := completionScript(inv.Args[0])
	if !ok {
		return &UsageError{Message: fmt.Sprintf("unsupported shell %q; choose bash, zsh, fish or powershell", inv.Args[0])}
	}
	_, err := io.WriteString(inv.Output.Stdout(), script)
	return err
}

func completeCommand() *Command {
	return &Command{
		Name:        completeCommandName,
		Summary:     "Provide shell completion candidates",
		Usage:       "jitguard __complete [<words...>] [--current=<prefix>]",
		Description: "Internal candidate provider used by the generated shell completion scripts.",
		Hidden:      true,
		RawArgs:     true,
		Run: func(ctx context.Context, inv *Invocation) error {
			inv.App.runCompletionCandidates(ctx, inv)
			return nil
		},
	}
}

func (a *App) runCompletionCandidates(ctx context.Context, inv *Invocation) {
	line := parseCompletionWords(inv.Args)
	endpoint := resolveCompletionEndpoint(line, a.deps.Getenv)
	loader := a.completionOptionsLoader()
	loaded := false
	var options []api.RequestOption
	loadOptions := func() []api.RequestOption {
		if !loaded {
			options = loader.load(ctx, endpoint)
			loaded = true
		}
		return options
	}
	candidates := completionCandidates(a.catalog(), line, loadOptions)
	writeCompletionCandidates(inv.Output.Stdout(), candidates)
}

func writeCompletionCandidates(w io.Writer, candidates []string) {
	if w == nil {
		return
	}
	for _, candidate := range candidates {
		if candidate == "" || strings.ContainsAny(candidate, "\r\n") {
			continue
		}
		fmt.Fprintln(w, candidate)
	}
}
