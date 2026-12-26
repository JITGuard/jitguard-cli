package cli

import (
	"flag"
	"io"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/duration"
	"github.com/JITGuard/jitguard-cli/internal/requestopts"
)

const completeCurrentMarker = "--current="

// completionLine is the parsed partial command line ending at the cursor.
type completionLine struct {
	current          string
	positionals      []string
	afterDoubleDash  bool
	pendingValueFlag bool
	endpoint         string
	endpointSet      bool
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

func parseCompletionWords(args []string) completionLine {
	return parseCompletionLine(resolveCompletionWords(args))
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
			name, value, hasValue, isFlag := parseFlagToken(word)
			if !isFlag {
				line.positionals = append(line.positionals, word)
				continue
			}
			if !hasValue && rootValueFlag(name) {
				if i+1 < len(preceding) {
					if name == "endpoint" {
						line.endpoint, line.endpointSet = preceding[i+1], true
					}
					i++
				} else {
					line.pendingValueFlag = true
				}
				continue
			}
			if name == "endpoint" {
				line.endpoint, line.endpointSet = value, true
			}
			continue
		}
		line.positionals = append(line.positionals, word)
	}
	return line
}

func resolveCompletionEndpoint(line completionLine, getenv func(string) string) string {
	if line.endpointSet {
		return line.endpoint
	}
	if getenv != nil {
		if env := strings.TrimSpace(getenv(EnvEndpoint)); env != "" {
			return env
		}
	}
	return api.DefaultOrigin
}

func isFlagToken(word string) bool {
	return len(word) > 1 && strings.HasPrefix(word, "-") && !looksLikeNegativeNumber(word)
}

func completionCandidates(catalog commandCatalog, line completionLine, loadOptions func() []api.RequestOption) []string {
	if line.pendingValueFlag {
		return nil
	}
	if !line.afterDoubleDash && isFlagToken(line.current) {
		return completeFlagCandidates(catalog, line.positionals, line.current)
	}
	if len(line.positionals) == 0 {
		candidates := catalog.visibleNames()
		options := completionOptionsFrom(loadOptions)
		candidates = append(candidates, accountCandidates(options, catalog.isReserved)...)
		return filterCandidates(candidates, line.current)
	}
	first := line.positionals[0]
	if command, ok := catalog.commands[first]; ok {
		if command.Hidden {
			return nil
		}
		rest := line.positionals[1:]
		switch first {
		case "request":
			return completeRequestPositionals(loadOptions, rest, line.current)
		case "completion":
			if len(rest) != 0 {
				return nil
			}
			return filterCandidates(completionShellNames(), line.current)
		case "help":
			if len(rest) != 0 {
				return nil
			}
			return filterCandidates(catalog.visibleNames(), line.current)
		default:
			return nil
		}
	}
	if catalog.isReserved(first) {
		return nil
	}
	return completeRequestPositionals(loadOptions, line.positionals, line.current)
}

func completeRequestPositionals(loadOptions func() []api.RequestOption, completed []string, current string) []string {
	if len(completed) > 2 {
		return nil
	}
	options := completionOptionsFrom(loadOptions)
	if len(options) == 0 {
		return nil
	}
	switch len(completed) {
	case 0:
		return filterCandidates(accountCandidates(options, nil), current)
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
		return filterCandidates(duration.Suggestions(option.MaxDurationSeconds), current)
	default:
		return nil
	}
}

func completionOptionsFrom(loadOptions func() []api.RequestOption) []api.RequestOption {
	if loadOptions == nil {
		return nil
	}
	return loadOptions()
}

func completeFlagCandidates(catalog commandCatalog, positionals []string, current string) []string {
	if len(positionals) == 0 {
		return filterCandidates(rootFlagCandidates(), current)
	}
	first := positionals[0]
	if command, ok := catalog.commands[first]; ok {
		if command.Hidden {
			return nil
		}
		return filterCandidates(commandFlagCandidates(command), current)
	}
	if catalog.isReserved(first) {
		return nil
	}
	return filterCandidates(commandFlagCandidates(catalog.commands["request"]), current)
}

func rootFlagCandidates() []string {
	fs := flag.NewFlagSet("jitguard", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var globals GlobalOptions
	registerRootFlags(fs, &globals)
	return flagNames(fs)
}

func commandFlagCandidates(command *Command) []string {
	if command == nil {
		return nil
	}
	fs := flag.NewFlagSet("jitguard", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var globals GlobalOptions
	globals.register(fs)
	if command.Flags != nil {
		command.Flags(fs)
	}
	return flagNames(fs)
}

func flagNames(fs *flag.FlagSet) []string {
	names := make([]string, 0)
	fs.VisitAll(func(f *flag.Flag) {
		if f.Name != "" {
			names = append(names, "--"+f.Name)
		}
	})
	return names
}

func accountCandidates(options []api.RequestOption, exclude func(string) bool) []string {
	accounts := requestopts.Accounts(options)
	candidates := make([]string, 0, len(accounts)*2)
	appendCandidate := func(value string) {
		if value == "" || (exclude != nil && exclude(value)) {
			return
		}
		candidates = append(candidates, value)
	}
	for _, account := range accounts {
		appendCandidate(account.ID)
		if account.Name != account.ID {
			appendCandidate(account.Name)
		}
	}
	return candidates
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
