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
	// IsTTY reports whether stdout is an interactive terminal (enables the request wizard).
	IsTTY bool
	// Stdin is the interactive input stream for the request wizard (defaults to os.Stdin).
	Stdin io.Reader
	// RunWizard overrides the interactive request wizard (tests).
	RunWizard WizardRunFunc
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
	if d.RunWizard == nil {
		d.RunWizard = defaultWizardRunner(d)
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
	Flags       func(fs *flag.FlagSet)
	Run         func(ctx context.Context, inv *Invocation) error
}

// App holds registered commands and the process dependencies.
type App struct {
	deps     Deps
	commands map[string]*Command
	order    []*Command
}

// New builds an App with the built-in commands registered.
func New(deps Deps) *App {
	app := &App{
		deps:     deps.withDefaults(),
		commands: map[string]*Command{},
	}
	app.register(loginCommand())
	app.register(requestCommand())
	app.register(versionCommand())
	app.register(helpCommand())
	return app
}

func (a *App) register(command *Command) {
	a.commands[command.Name] = command
	a.order = append(a.order, command)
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
	client, err := api.NewClient(api.Options{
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

// AuthenticatedClient builds an API client whose bearer token comes from store and refreshes rotated tokens on 401.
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

// Run parses args and executes the selected command, returning an exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	var globals GlobalOptions
	var versionFlag bool

	root := flag.NewFlagSet("jitguard", flag.ContinueOnError)
	root.SetOutput(io.Discard)
	globals.register(root)
	root.BoolVar(&versionFlag, "version", false, "print the CLI version")

	if err := root.Parse(args); err != nil {
		return a.handleRootError(err)
	}
	if versionFlag {
		out := NewOutput(a.deps.Stdout, a.deps.Stderr, globals.JSON)
		return a.runVersion(out)
	}
	rest := root.Args()
	if len(rest) == 0 {
		if globals.Help {
			a.printRootUsage(a.deps.Stdout)
			return exitcode.OK
		}
		if a.deps.IsTTY && !globals.JSON {
			out := NewOutput(a.deps.Stdout, a.deps.Stderr, globals.JSON)
			inv := &Invocation{App: a, Output: out, Global: &globals}
			if err := runRequest(ctx, inv); err != nil {
				return a.handleCommandError(out, a.commands["request"], err)
			}
			return exitcode.OK
		}
		a.printRootUsage(a.deps.Stderr)
		return exitcode.Usage
	}

	name := rest[0]
	command, ok := a.commands[name]
	if !ok && !reservedCommandNames[name] {
		return a.runRequestInvocation(ctx, &globals, a.commands["request"], rest)
	}
	if !ok {
		fmt.Fprintf(a.deps.Stderr, "Error: unknown command %q\n\n", name)
		a.printRootUsage(a.deps.Stderr)
		return exitcode.Usage
	}
	if command.Name == "request" {
		return a.runRequestInvocation(ctx, &globals, command, rest[1:])
	}

	cmdFlags := flag.NewFlagSet("jitguard "+command.Name, flag.ContinueOnError)
	cmdFlags.SetOutput(io.Discard)
	globals.register(cmdFlags)
	if command.Flags != nil {
		command.Flags(cmdFlags)
	}
	if err := cmdFlags.Parse(rest[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			a.printCommandUsage(a.deps.Stdout, command)
			return exitcode.OK
		}
		fmt.Fprintf(a.deps.Stderr, "Error: %v\n\n", err)
		a.printCommandUsage(a.deps.Stderr, command)
		return exitcode.Usage
	}
	if globals.Help {
		a.printCommandUsage(a.deps.Stdout, command)
		return exitcode.OK
	}

	out := NewOutput(a.deps.Stdout, a.deps.Stderr, globals.JSON)
	inv := &Invocation{App: a, Output: out, Global: &globals, Args: cmdFlags.Args()}
	if err := command.Run(ctx, inv); err != nil {
		return a.handleCommandError(out, command, err)
	}
	return exitcode.OK
}

func (a *App) runRequestInvocation(ctx context.Context, globals *GlobalOptions, command *Command, args []string) int {
	parsed, err := parseRequestArgs(args, globals)
	if err != nil {
		fmt.Fprintf(a.deps.Stderr, "Error: %v\n\n", err)
		a.printCommandUsage(a.deps.Stderr, command)
		return exitcode.Usage
	}
	if globals.Help || parsed.Help {
		a.printCommandUsage(a.deps.Stdout, command)
		return exitcode.OK
	}
	out := NewOutput(a.deps.Stdout, a.deps.Stderr, globals.JSON)
	inv := &Invocation{
		App:       a,
		Output:    out,
		Global:    globals,
		Args:      parsed.Positionals,
		Reason:    parsed.Reason,
		ReasonSet: parsed.ReasonSet,
	}
	if err := command.Run(ctx, inv); err != nil {
		return a.handleCommandError(out, command, err)
	}
	return exitcode.OK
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
	for _, command := range a.order {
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
