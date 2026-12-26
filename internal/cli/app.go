// Package cli is the command/flag architecture and shared plumbing for the jitguard CLI.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
	"github.com/JITGuard/jitguard-cli/internal/exitcode"
)

// EnvEndpoint overrides the API origin; --endpoint takes precedence over it.
const EnvEndpoint = "JITGUARD_ENDPOINT"

// Deps holds the process and test seams for the CLI.
type Deps struct {
	Version    string
	Stdout     io.Writer
	Stderr     io.Writer
	Getenv     func(string) string
	Hostname   func() (string, error)
	Platform   string
	HTTPClient *http.Client
	// Store injects a credential store directly (tests); OpenStore is used when nil.
	Store credstore.Store
	// OpenStore opens the OS keychain or file fallback and receives the warning callback.
	OpenStore func(warn func(message string)) (credstore.Store, error)
	Sleep     func(ctx context.Context, duration time.Duration) error
	Now       func() time.Time
	// Stdin supplies interactive input for prompts and the request wizard.
	Stdin io.Reader
	// IsTTY reports whether interactive prompting is possible.
	IsTTY func(io.Reader) bool
	// NewIdempotencyKey mints one fresh key per logical mutating action.
	NewIdempotencyKey func() (string, error)
	// RunWizard overrides the interactive request wizard (tests).
	RunWizard WizardRunFunc
	// NewAPIClient builds API clients (tests); nil uses api.NewClient.
	NewAPIClient func(api.Options) (*api.Client, error)
	// CompletionCacheDir overrides the local completion options cache directory (tests).
	CompletionCacheDir string
	// CompletionCacheTTL overrides how long completion options stay fresh (default 60s).
	CompletionCacheTTL time.Duration
}

func (d Deps) withDefaults() Deps {
	if strings.TrimSpace(d.Version) == "" {
		d.Version = api.DefaultVersion
	}
	if d.Stdout == nil {
		d.Stdout = io.Discard
	}
	if d.Stderr == nil {
		d.Stderr = io.Discard
	}
	if d.Getenv == nil {
		d.Getenv = func(string) string { return "" }
	}
	if d.Hostname == nil {
		d.Hostname = os.Hostname
	}
	if strings.TrimSpace(d.Platform) == "" {
		d.Platform = runtime.GOOS + "/" + runtime.GOARCH
	}
	if d.OpenStore == nil {
		d.OpenStore = func(warn func(message string)) (credstore.Store, error) {
			return credstore.Open(warn)
		}
	}
	if d.Sleep == nil {
		d.Sleep = defaultSleep
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Stdin == nil {
		d.Stdin = os.Stdin
	}
	if d.IsTTY == nil {
		d.IsTTY = isTerminal
	}
	if d.NewIdempotencyKey == nil {
		d.NewIdempotencyKey = generateIdempotencyKey
	}
	if d.RunWizard == nil {
		d.RunWizard = defaultWizardRunner(d)
	}
	if d.NewAPIClient == nil {
		d.NewAPIClient = api.NewClient
	}
	return d
}

func defaultSleep(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Command is one subcommand with its own flags and run function.
type Command struct {
	Name        string
	Summary     string
	Usage       string
	Description string
	Hidden      bool
	// RawArgs passes arguments to Run unparsed, for commands that interpret a partial command line.
	RawArgs bool
	Flags   func(fs *flag.FlagSet)
	Run     func(ctx context.Context, inv *Invocation) error
}

// App holds registered commands and the process dependencies.
type App struct {
	deps     Deps
	commands map[string]*Command
	order    []*Command
}

// builtinCommands is the single source of command metadata for registration, help and completion.
func builtinCommands() []*Command {
	return []*Command{
		loginCommand(),
		requestCommand(),
		logoutCommand(),
		devicesCommand(),
		statusCommand(),
		showCommand(),
		watchCommand(),
		historyCommand(),
		extendCommand(),
		endCommand(),
		approvalsCommand(),
		approveCommand(),
		denyCommand(),
		completionCommand(),
		completeCommand(),
		versionCommand(),
		helpCommand(),
	}
}

// New builds an App with the built-in commands registered.
func New(deps Deps) *App {
	app := &App{
		deps:     deps.withDefaults(),
		commands: map[string]*Command{},
	}
	for _, command := range builtinCommands() {
		app.register(command)
	}
	return app
}

func (a *App) register(command *Command) {
	a.commands[command.Name] = command
	a.order = append(a.order, command)
}

// commandCatalog is the read-only command surface shared by help and completion.
type commandCatalog struct {
	commands map[string]*Command
	order    []*Command
}

func (a *App) catalog() commandCatalog {
	return commandCatalog{commands: a.commands, order: a.order}
}

func (c commandCatalog) visible() []*Command {
	visible := make([]*Command, 0, len(c.order))
	for _, command := range c.order {
		if !command.Hidden {
			visible = append(visible, command)
		}
	}
	return visible
}

func (c commandCatalog) visibleNames() []string {
	visible := c.visible()
	names := make([]string, 0, len(visible))
	for _, command := range visible {
		names = append(names, command.Name)
	}
	return names
}

func (c commandCatalog) isReserved(name string) bool {
	_, ok := c.commands[name]
	return ok
}

// GlobalOptions are parsed both before and after the subcommand name.
type GlobalOptions struct {
	Endpoint string
	JSON     bool
	Help     bool
}

func (g *GlobalOptions) register(fs *flag.FlagSet) {
	fs.StringVar(&g.Endpoint, "endpoint", g.Endpoint, "JITGuard API origin (default "+api.DefaultOrigin+", or $"+EnvEndpoint+")")
	fs.BoolVar(&g.JSON, "json", g.JSON, "write machine-readable JSON to stdout")
	fs.BoolVar(&g.Help, "help", g.Help, "show help")
}

// Invocation is the parsed command context handed to a command's Run.
type Invocation struct {
	App       *App
	Output    *Output
	Global    *GlobalOptions
	Args      []string
	Reason    string
	ReasonSet bool
}

// UsageError marks invalid invocation or configuration and exits with code 2.
type UsageError struct {
	Message string
}

func (e *UsageError) Error() string { return e.Message }

// now returns the injected clock for deterministic output.
func (inv *Invocation) now() time.Time { return inv.App.deps.Now() }

// Endpoint resolves --endpoint, then JITGUARD_ENDPOINT, then production.
func (inv *Invocation) Endpoint() string {
	endpoint := strings.TrimSpace(inv.Global.Endpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(inv.App.deps.Getenv(EnvEndpoint))
	}
	if endpoint == "" {
		return api.DefaultOrigin
	}
	return endpoint
}

// NewClient builds the shared unauthenticated API client for this invocation.
func (inv *Invocation) NewClient() (*api.Client, error) {
	client, err := inv.App.deps.NewAPIClient(api.Options{
		Endpoint:   inv.Endpoint(),
		Version:    inv.App.deps.Version,
		HTTPClient: inv.App.deps.HTTPClient,
		Stderr:     inv.Output.Stderr(),
	})
	if err != nil {
		return nil, &UsageError{Message: err.Error()}
	}
	return client, nil
}

// AuthenticatedClient builds an API client whose bearer token comes from store and refreshes rotated tokens on 401 or 403.
func (inv *Invocation) AuthenticatedClient(store credstore.Store) (*api.Client, error) {
	client, err := inv.NewClient()
	if err != nil {
		return nil, err
	}
	client.SetTokenSource(api.NewSessionSource(store, client))
	return client, nil
}

// OpenStore returns the injected credential store or opens the OS keychain or file fallback.
func (a *App) OpenStore(out *Output) (credstore.Store, error) {
	if a.deps.Store != nil {
		return a.deps.Store, nil
	}
	return a.deps.OpenStore(func(message string) {
		out.Warnf("%s", message)
	})
}

func (a *App) stdoutIsTTY() bool {
	reader, ok := a.deps.Stdout.(io.Reader)
	if !ok {
		return false
	}
	return a.deps.IsTTY(reader)
}

// Run parses args and executes the selected command, returning an exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	index, token, hasPositional := findFirstPositional(args)
	if hasPositional {
		if command, ok := a.commands[token]; ok {
			commandArgs := make([]string, 0, len(args)-1)
			commandArgs = append(commandArgs, args[:index]...)
			commandArgs = append(commandArgs, args[index+1:]...)
			if command.RawArgs {
				return a.runRawCommand(ctx, command, commandArgs)
			}
			return a.runCommand(ctx, command, commandArgs)
		}
		if a.catalog().isReserved(token) {
			fmt.Fprintf(a.deps.Stderr, "Error: unknown command %q\n\n", token)
			a.printRootUsage(a.deps.Stderr)
			return exitcode.Usage
		}
		return a.runCommand(ctx, a.commands["request"], args)
	}

	globals, versionFlag, reason, reasonSet, err := a.parseRootFlags(args)
	if err != nil {
		return a.handleRootError(err)
	}
	if versionFlag {
		out := NewOutput(a.deps.Stdout, a.deps.Stderr, globals.JSON)
		return a.runVersion(out)
	}
	if globals.Help {
		a.printRootUsage(a.deps.Stdout)
		return exitcode.OK
	}
	if a.stdoutIsTTY() && !globals.JSON {
		return a.executeCommand(ctx, a.commands["request"], parsedInvocation{
			globals:   globals,
			reason:    reason,
			reasonSet: reasonSet,
		})
	}
	a.printRootUsage(a.deps.Stderr)
	return exitcode.Usage
}

type parsedInvocation struct {
	globals   GlobalOptions
	args      []string
	reason    string
	reasonSet bool
}

func registerRootFlags(fs *flag.FlagSet, globals *GlobalOptions) *bool {
	globals.register(fs)
	registerRequestFlags(fs)
	return fs.Bool("version", false, "print the CLI version")
}

func (a *App) parseRootFlags(args []string) (GlobalOptions, bool, string, bool, error) {
	var globals GlobalOptions
	fs := flag.NewFlagSet("jitguard", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	versionFlag := registerRootFlags(fs, &globals)
	if _, err := parseInterspersed(fs, args); err != nil {
		return globals, false, "", false, err
	}
	reason, reasonSet := flagStringValue(fs, "reason")
	return globals, *versionFlag, reason, reasonSet, nil
}

func (a *App) runRawCommand(ctx context.Context, command *Command, args []string) int {
	out := NewOutput(a.deps.Stdout, a.deps.Stderr, false)
	inv := &Invocation{App: a, Output: out, Global: &GlobalOptions{}, Args: args}
	if err := command.Run(ctx, inv); err != nil {
		return a.handleCommandError(out, command, err)
	}
	return exitcode.OK
}

func (a *App) runCommand(ctx context.Context, command *Command, args []string) int {
	parsed, err := parseCommandFlags(command, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			a.printCommandUsage(a.deps.Stdout, command)
			return exitcode.OK
		}
		fmt.Fprintf(a.deps.Stderr, "Error: %v\n\n", err)
		a.printCommandUsage(a.deps.Stderr, command)
		return exitcode.Usage
	}
	return a.executeCommand(ctx, command, parsed)
}

func parseCommandFlags(command *Command, args []string) (parsedInvocation, error) {
	var parsed parsedInvocation
	fs := flag.NewFlagSet("jitguard "+command.Name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	parsed.globals.register(fs)
	if command.Flags != nil {
		command.Flags(fs)
	}
	positionals, err := parseInterspersed(fs, args)
	if err != nil {
		return parsed, err
	}
	parsed.args = positionals
	parsed.reason, parsed.reasonSet = flagStringValue(fs, "reason")
	return parsed, nil
}

func (a *App) executeCommand(ctx context.Context, command *Command, parsed parsedInvocation) int {
	if parsed.globals.Help {
		a.printCommandUsage(a.deps.Stdout, command)
		return exitcode.OK
	}
	out := NewOutput(a.deps.Stdout, a.deps.Stderr, parsed.globals.JSON)
	inv := &Invocation{
		App:       a,
		Output:    out,
		Global:    &parsed.globals,
		Args:      parsed.args,
		Reason:    parsed.reason,
		ReasonSet: parsed.reasonSet,
	}
	if err := command.Run(ctx, inv); err != nil {
		return a.handleCommandError(out, command, err)
	}
	return exitcode.OK
}

func flagStringValue(fs *flag.FlagSet, name string) (string, bool) {
	f := fs.Lookup(name)
	if f == nil {
		return "", false
	}
	set := false
	fs.Visit(func(visited *flag.Flag) {
		if visited.Name == name {
			set = true
		}
	})
	return f.Value.String(), set
}

// parseFlagToken splits a flag token such as --endpoint=value into its name and inline value.
func parseFlagToken(arg string) (name, value string, hasValue, ok bool) {
	if !isFlagToken(arg) {
		return "", "", false, false
	}
	trimmed := strings.TrimPrefix(arg, "-")
	trimmed = strings.TrimPrefix(trimmed, "-")
	if trimmed == "" {
		return "", "", false, false
	}
	if cut := strings.IndexByte(trimmed, '='); cut >= 0 {
		return trimmed[:cut], trimmed[cut+1:], true, true
	}
	return trimmed, "", false, true
}

func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	positionals := make([]string, 0, len(args))
	for len(args) > 0 {
		arg := args[0]
		if arg == "--" {
			return append(positionals, args[1:]...), nil
		}
		name, _, hasValue, isFlag := parseFlagToken(arg)
		if !isFlag {
			positionals = append(positionals, arg)
			args = args[1:]
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			if err := fs.Parse(args[:1]); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("flag provided but not defined: -%s", name)
		}
		consume := 1
		boolFlag, isBool := f.Value.(interface{ IsBoolFlag() bool })
		if !hasValue && !(isBool && boolFlag.IsBoolFlag()) && len(args) > 1 {
			consume = 2
		}
		if err := fs.Parse(args[:consume]); err != nil {
			return nil, err
		}
		args = args[consume:]
	}
	return positionals, nil
}

func findFirstPositional(args []string) (int, string, bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return i + 1, args[i+1], true
			}
			return 0, "", false
		}
		name, _, hasValue, isFlag := parseFlagToken(arg)
		if !isFlag {
			return i, arg, true
		}
		if hasValue || rootBoolFlag(name) {
			continue
		}
		if rootValueFlag(name) && i+1 < len(args) {
			i++
		}
	}
	return 0, "", false
}

func rootValueFlag(name string) bool {
	return name == "endpoint" || name == "reason"
}

func rootBoolFlag(name string) bool {
	switch name {
	case "json", "help", "h", "version":
		return true
	default:
		return false
	}
}

func looksLikeNegativeNumber(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' {
		return false
	}
	c := arg[1]
	return (c >= '0' && c <= '9') || (c == '.' && len(arg) > 2 && arg[2] >= '0' && arg[2] <= '9')
}

func (a *App) handleRootError(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		a.printRootUsage(a.deps.Stdout)
		return exitcode.OK
	}
	fmt.Fprintf(a.deps.Stderr, "Error: %v\n\n", err)
	a.printRootUsage(a.deps.Stderr)
	return exitcode.Usage
}

func (a *App) handleCommandError(out *Output, command *Command, err error) int {
	var statusErr *exitStatusError
	if errors.As(err, &statusErr) {
		return statusErr.code
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		out.Errorf("Cancelled.")
		return exitcode.Interrupted
	}
	var usageErr *UsageError
	if errors.As(err, &usageErr) {
		out.Errorf("Error: %s", usageErr.Message)
		a.printCommandUsage(a.deps.Stderr, command)
		return exitcode.Usage
	}
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		out.Errorf("Error: %s", upgradeErr.Error())
		out.Errorf("Upgrade the JITGuard CLI with your package manager, then try again.")
		return exitcode.UpgradeRequired
	}
	out.Errorf("Error: %v", err)
	return exitcode.Error
}

func (a *App) printRootUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: jitguard [global flags] <command> [command flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	for _, command := range a.catalog().visible() {
		fmt.Fprintf(w, "  %-10s %s\n", command.Name, command.Summary)
	}
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Global flags:")
	fs := flag.NewFlagSet("jitguard", flag.ContinueOnError)
	fs.SetOutput(w)
	var globals GlobalOptions
	globals.register(fs)
	fs.Bool("version", false, "print the CLI version")
	fs.PrintDefaults()
}

func (a *App) printCommandUsage(w io.Writer, command *Command) {
	usage := command.Usage
	if usage == "" {
		usage = "jitguard " + command.Name + " [flags]"
	}
	fmt.Fprintf(w, "Usage: %s\n", usage)
	if command.Description != "" {
		fmt.Fprintln(w, "")
		fmt.Fprintln(w, command.Description)
	}
	fs := flag.NewFlagSet("jitguard "+command.Name, flag.ContinueOnError)
	fs.SetOutput(w)
	var globals GlobalOptions
	globals.register(fs)
	if command.Flags != nil {
		command.Flags(fs)
	}
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Flags:")
	fs.PrintDefaults()
}

func renderVersion(out *Output, version string) error {
	if out.IsJSON() {
		return out.WriteJSON(map[string]string{"version": version})
	}
	out.Human("jitguard %s\n", version)
	return nil
}

func (a *App) runVersion(out *Output) int {
	if err := renderVersion(out, a.deps.Version); err != nil {
		out.Errorf("Error: %v", err)
		return exitcode.Error
	}
	return exitcode.OK
}

func versionCommand() *Command {
	return &Command{
		Name:        "version",
		Summary:     "Print the CLI version",
		Usage:       "jitguard version [--json]",
		Description: "Prints the jitguard CLI version.",
		Run: func(_ context.Context, inv *Invocation) error {
			if len(inv.Args) != 0 {
				return &UsageError{Message: "version does not accept positional arguments"}
			}
			return renderVersion(inv.Output, inv.App.deps.Version)
		},
	}
}

func helpCommand() *Command {
	return &Command{
		Name:        "help",
		Summary:     "Show help for a command",
		Usage:       "jitguard help [command]",
		Description: "Shows the root usage, or the usage for one command.",
		Run: func(_ context.Context, inv *Invocation) error {
			if len(inv.Args) == 0 {
				inv.App.printRootUsage(inv.Output.Stdout())
				return nil
			}
			if len(inv.Args) > 1 {
				return &UsageError{Message: "help accepts at most one command name"}
			}
			command, ok := inv.App.commands[inv.Args[0]]
			if !ok {
				return &UsageError{Message: fmt.Sprintf("unknown command %q", inv.Args[0])}
			}
			inv.App.printCommandUsage(inv.Output.Stdout(), command)
			return nil
		},
	}
}
