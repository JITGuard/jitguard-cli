package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requestopts"
)

const (
	completeCommandName       = "__complete"
	completeCurrentMarker     = "--current="
	completionFetchTimeout    = 2 * time.Second
	completionCacheVersion    = 1
	defaultCompletionCacheTTL = 60 * time.Second
)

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
			"  bash:       eval \"$(jitguard completion bash)\" in ~/.bashrc\n" +
			"  zsh:        jitguard completion zsh > \"${fpath[1]}/_jitguard\"\n" +
			"  fish:       jitguard completion fish > ~/.config/fish/completions/jitguard.fish\n" +
			"  powershell: add \"jitguard completion powershell | Out-String | Invoke-Expression\" to $PROFILE",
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
		Run: func(ctx context.Context, inv *Invocation) error {
			inv.App.runCompletionCandidates(ctx, inv.Args, inv.Endpoint())
			return nil
		},
	}
}

func (a *App) runCompletionCandidates(ctx context.Context, args []string, forcedEndpoint string) {
	words := resolveCompletionWords(args)
	endpoint := resolveCompletionEndpoint(words, forcedEndpoint, a.deps.Getenv)
	line := parseCompletionLine(words)
	candidates := a.completionCandidates(ctx, line, endpoint)
	writeCompletionCandidates(a.deps.Stdout, candidates)
}

func resolveCompletionWords(args []string) []string {
	if len(args) > 0 && strings.HasPrefix(args[len(args)-1], completeCurrentMarker) {
		current := strings.TrimPrefix(args[len(args)-1], completeCurrentMarker)
		words := make([]string, 0, len(args))
		words = append(words, args[:len(args)-1]...)
		words = append(words, current)
		return words
	}
	if len(args) == 0 {
		return []string{""}
	}
	return args
}

func resolveCompletionEndpoint(words []string, forced string, getenv func(string) string) string {
	if value, found := endpointFromCompletionWords(words); found {
		return value
	}
	if strings.TrimSpace(forced) != "" {
		return forced
	}
	if getenv != nil {
		if env := strings.TrimSpace(getenv(EnvEndpoint)); env != "" {
			return env
		}
	}
	return api.DefaultOrigin
}

func endpointFromCompletionWords(words []string) (string, bool) {
	value := ""
	found := false
	afterDoubleDash := false
	for i := 0; i < len(words); i++ {
		word := words[i]
		if word == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash {
			continue
		}
		name, flagValue, hasValue := splitFlag(word)
		if name != "endpoint" {
			continue
		}
		if hasValue {
			value = flagValue
			found = true
			continue
		}
		if i+1 < len(words) {
			value = words[i+1]
			found = true
			i++
		}
	}
	return value, found
}

type completionLine struct {
	current          string
	positionals      []string
	afterDoubleDash  bool
	pendingValueFlag bool
}

func parseCompletionLine(words []string) completionLine {
	line := completionLine{}
	if len(words) == 0 {
		return line
	}
	line.current = words[len(words)-1]
	preceding := words[:len(words)-1]
	for i := 0; i < len(preceding); i++ {
		word := preceding[i]
		if !line.afterDoubleDash && word == "--" {
			line.afterDoubleDash = true
			continue
		}
		if !line.afterDoubleDash && isFlagToken(word) {
			name, _, hasValue := splitFlag(word)
			if !hasValue && isCompletionValueFlag(name) {
				if i+1 < len(preceding) {
					i++
				} else {
					line.pendingValueFlag = true
				}
			}
			continue
		}
		line.positionals = append(line.positionals, word)
	}
	return line
}

func splitFlag(word string) (name, value string, hasValue bool) {
	if word == "" || word == "-" || !strings.HasPrefix(word, "-") {
		return "", "", false
	}
	trimmed := strings.TrimLeft(word, "-")
	if trimmed == "" {
		return "", "", false
	}
	if cut := strings.IndexByte(trimmed, '='); cut >= 0 {
		return trimmed[:cut], trimmed[cut+1:], true
	}
	return trimmed, "", false
}

func isFlagToken(word string) bool {
	return len(word) > 1 && strings.HasPrefix(word, "-") && !looksLikeNegativeNumber(word)
}

func isCompletionValueFlag(name string) bool {
	switch name {
	case "endpoint", "reason":
		return true
	default:
		return false
	}
}

func (a *App) completionCandidates(ctx context.Context, line completionLine, endpoint string) []string {
	if line.pendingValueFlag {
		return nil
	}
	if !line.afterDoubleDash && isFlagToken(line.current) {
		return a.completeFlagCandidates(line.positionals, line.current)
	}
	if len(line.positionals) == 0 {
		return a.completeRoot(ctx, line.current, endpoint)
	}
	first := line.positionals[0]
	if command, ok := a.commands[first]; ok {
		if command.Hidden {
			return nil
		}
		rest := line.positionals[1:]
		switch first {
		case "request":
			return a.completeRequestPositionals(ctx, rest, line.current, endpoint)
		case "completion":
			if len(rest) != 0 {
				return nil
			}
			return filterCandidates([]string{"bash", "zsh", "fish", "powershell"}, line.current)
		case "help":
			if len(rest) != 0 {
				return nil
			}
			return filterCandidates(a.visibleCommandNames(), line.current)
		default:
			return nil
		}
	}
	if reservedCommandNames[first] {
		return nil
	}
	return a.completeRequestPositionals(ctx, line.positionals, line.current, endpoint)
}

func (a *App) completeRoot(ctx context.Context, current, endpoint string) []string {
	candidates := a.visibleCommandNames()
	options := a.loadCompletionOptions(ctx, endpoint)
	for _, account := range requestopts.Accounts(options) {
		if account.ID != "" && !reservedCommandNames[account.ID] {
			candidates = append(candidates, account.ID)
		}
		if account.Name != "" && account.Name != account.ID && !reservedCommandNames[account.Name] {
			candidates = append(candidates, account.Name)
		}
	}
	return filterCandidates(candidates, current)
}

func (a *App) completeRequestPositionals(ctx context.Context, completed []string, current, endpoint string) []string {
	if len(completed) > 2 {
		return nil
	}
	options := a.loadCompletionOptions(ctx, endpoint)
	if len(options) == 0 {
		return nil
	}
	switch len(completed) {
	case 0:
		candidates := make([]string, 0)
		for _, account := range requestopts.Accounts(options) {
			if account.ID != "" {
				candidates = append(candidates, account.ID)
			}
			if account.Name != "" && account.Name != account.ID {
				candidates = append(candidates, account.Name)
			}
		}
		return filterCandidates(candidates, current)
	case 1:
		account, err := matchAccount(requestopts.Accounts(options), completed[0])
		if err != nil {
			return nil
		}
		return filterCandidates(permissionSetCandidates(options, account.ID), current)
	case 2:
		account, err := matchAccount(requestopts.Accounts(options), completed[0])
		if err != nil {
			return nil
		}
		option, err := matchPermissionSet(requestopts.PermissionSets(options, account.ID), account, completed[1])
		if err != nil {
			return nil
		}
		return filterCandidates(durationCandidates(option.MaxDurationSeconds), current)
	default:
		return nil
	}
}

func (a *App) completeFlagCandidates(positionals []string, current string) []string {
	if len(positionals) == 0 {
		return filterCandidates(a.flagCandidates(nil), current)
	}
	first := positionals[0]
	if command, ok := a.commands[first]; ok {
		if command.Hidden {
			return nil
		}
		return filterCandidates(a.flagCandidates(command), current)
	}
	if reservedCommandNames[first] {
		return nil
	}
	return filterCandidates(a.flagCandidates(a.commands["request"]), current)
}

func (a *App) flagCandidates(command *Command) []string {
	fs := flag.NewFlagSet("jitguard", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var globals GlobalOptions
	globals.register(fs)
	if command == nil {
		registerRequestFlags(fs)
		fs.Bool("version", false, "print the CLI version")
	} else if command.Flags != nil {
		command.Flags(fs)
	}
	candidates := make([]string, 0)
	fs.VisitAll(func(f *flag.Flag) {
		if f.Name != "" {
			candidates = append(candidates, "--"+f.Name)
		}
	})
	return candidates
}

func (a *App) visibleCommandNames() []string {
	names := make([]string, 0, len(a.order))
	for _, command := range a.order {
		if command.Hidden {
			continue
		}
		names = append(names, command.Name)
	}
	return names
}

func permissionSetCandidates(options []api.RequestOption, accountID string) []string {
	items := requestopts.PermissionSets(options, accountID)
	candidates := make([]string, 0, len(items)*2)
	for _, item := range items {
		if item.PermissionSetARN != "" {
			candidates = append(candidates, item.PermissionSetARN)
		}
		if item.PermissionSetName != "" && item.PermissionSetName != item.PermissionSetARN {
			candidates = append(candidates, item.PermissionSetName)
		}
	}
	return candidates
}

type completionDurationChoice struct {
	label   string
	seconds int
}

var completionDurationChoices = []completionDurationChoice{
	{label: "5m", seconds: 300},
	{label: "10m", seconds: 600},
	{label: "15m", seconds: 900},
	{label: "30m", seconds: 1800},
	{label: "45m", seconds: 2700},
	{label: "1h", seconds: 3600},
	{label: "90m", seconds: 5400},
	{label: "2h", seconds: 7200},
	{label: "4h", seconds: 14400},
	{label: "8h", seconds: 28800},
	{label: "12h", seconds: 43200},
	{label: "24h", seconds: 86400},
	{label: "48h", seconds: 172800},
}

func durationCandidates(maxSeconds int) []string {
	candidates := make([]string, 0, len(completionDurationChoices))
	for _, choice := range completionDurationChoices {
		if maxSeconds > 0 && choice.seconds > maxSeconds {
			continue
		}
		candidates = append(candidates, choice.label)
	}
	return candidates
}

func filterCandidates(candidates []string, prefix string) []string {
	lowerPrefix := strings.ToLower(prefix)
	seen := make(map[string]bool, len(candidates))
	filtered := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == "" || strings.ContainsAny(candidate, "\r\n") || seen[candidate] {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(candidate), lowerPrefix) {
			continue
		}
		seen[candidate] = true
		filtered = append(filtered, candidate)
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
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

type completionOptionsCache struct {
	Version int                           `json:"version"`
	Entries []completionOptionsCacheEntry `json:"entries"`
}

type completionOptionsCacheEntry struct {
	Endpoint  string              `json:"endpoint"`
	Caller    string              `json:"caller"`
	FetchedAt time.Time           `json:"fetchedAt"`
	Options   []api.RequestOption `json:"options"`
}

const maxCompletionCacheEntries = 32

func (a *App) completionCachePath() (string, bool) {
	if path := strings.TrimSpace(a.deps.CompletionCachePath); path != "" {
		return path, true
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(dir, "jitguard-cli", "completion-options.json"), true
}

func (a *App) completionCacheTTL() time.Duration {
	if a.deps.CompletionCacheTTL > 0 {
		return a.deps.CompletionCacheTTL
	}
	return defaultCompletionCacheTTL
}

func readCompletionOptionsCache(path, endpoint, caller string, now time.Time, ttl time.Duration) ([]api.RequestOption, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var cache completionOptionsCache
	if err := json.Unmarshal(data, &cache); err != nil || cache.Version != completionCacheVersion {
		return nil, false
	}
	for _, entry := range cache.Entries {
		if entry.Endpoint != endpoint || entry.Caller != caller {
			continue
		}
		age := now.Sub(entry.FetchedAt)
		if age < 0 {
			age = 0
		}
		if age >= ttl {
			return nil, false
		}
		options := append([]api.RequestOption(nil), entry.Options...)
		if options == nil {
			options = []api.RequestOption{}
		}
		return options, true
	}
	return nil, false
}

func writeCompletionOptionsCache(path, endpoint, caller string, fetchedAt time.Time, options []api.RequestOption) {
	cache := completionOptionsCache{Version: completionCacheVersion}
	if data, err := os.ReadFile(path); err == nil {
		var existing completionOptionsCache
		if json.Unmarshal(data, &existing) == nil && existing.Version == completionCacheVersion {
			cache.Entries = existing.Entries
		}
	}
	kept := make([]completionOptionsCacheEntry, 0, len(cache.Entries)+1)
	for _, entry := range cache.Entries {
		if entry.Endpoint == endpoint && entry.Caller == caller {
			continue
		}
		kept = append(kept, entry)
	}
	if options == nil {
		options = []api.RequestOption{}
	}
	kept = append(kept, completionOptionsCacheEntry{
		Endpoint:  endpoint,
		Caller:    caller,
		FetchedAt: fetchedAt.UTC(),
		Options:   options,
	})
	if len(kept) > maxCompletionCacheEntries {
		kept = kept[len(kept)-maxCompletionCacheEntries:]
	}
	cache.Entries = kept
	encoded, err := json.Marshal(cache)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".completion-options-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(encoded); err != nil {
		cleanup()
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

func (a *App) loadCompletionOptions(ctx context.Context, endpoint string) []api.RequestOption {
	if strings.TrimSpace(endpoint) == "" {
		return nil
	}
	client, err := api.NewClient(api.Options{
		Endpoint:   endpoint,
		Version:    a.deps.Version,
		HTTPClient: a.deps.HTTPClient,
		Stderr:     io.Discard,
	})
	if err != nil {
		return nil
	}
	store := a.deps.Store
	if store == nil {
		store, err = a.deps.OpenStore(func(string) {})
		if err != nil {
			return nil
		}
	}
	baseURL := client.BaseURL()
	credentials, err := store.Load(ctx, baseURL)
	if err != nil || credentials.Endpoint != baseURL || credentials.SessionID == "" || credentials.AccessToken == "" {
		return nil
	}
	caller := credentials.SessionID
	cachePath, cacheEnabled := a.completionCachePath()
	ttl := a.completionCacheTTL()
	now := a.deps.Now().UTC()
	if cacheEnabled {
		if options, fresh := readCompletionOptionsCache(cachePath, baseURL, caller, now, ttl); fresh {
			return options
		}
	}
	client.SetTokenSource(api.NewSessionSource(store, client))
	fetchCtx, cancel := context.WithTimeout(ctx, completionFetchTimeout)
	defer cancel()
	response, err := client.RequestOptions(fetchCtx)
	if err != nil || response == nil {
		return nil
	}
	if cacheEnabled {
		writeCompletionOptionsCache(cachePath, baseURL, caller, a.deps.Now().UTC(), response.Options)
	}
	return response.Options
}
