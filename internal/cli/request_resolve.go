package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/duration"
)

var (
	errAccountNotFound       = errors.New("account not found")
	errPermissionSetNotFound = errors.New("permission set not found")
)

type accountChoice struct {
	ID   string
	Name string
}

type ambiguousAccountError struct {
	Query      string
	Candidates []accountChoice
}

func (e *ambiguousAccountError) Error() string {
	names := make([]string, 0, len(e.Candidates))
	for _, candidate := range e.Candidates {
		names = append(names, fmt.Sprintf("%s (%s)", candidate.Name, candidate.ID))
	}
	return fmt.Sprintf("account %q is ambiguous; matches: %s", e.Query, strings.Join(names, ", "))
}

type ambiguousPermissionSetError struct {
	Query       string
	AccountID   string
	AccountName string
	Candidates  []api.RequestOption
}

func (e *ambiguousPermissionSetError) Error() string {
	candidates := make([]string, 0, len(e.Candidates))
	for _, candidate := range e.Candidates {
		candidates = append(candidates, fmt.Sprintf("%s (%s)", candidate.PermissionSetName, candidate.PermissionSetARN))
	}
	return fmt.Sprintf("permission set %q is ambiguous for account %q (%s); matches: %s",
		e.Query, e.AccountName, e.AccountID, strings.Join(candidates, ", "))
}

type notEligibleError struct {
	Query       string
	AccountID   string
	AccountName string
}

func (e *notEligibleError) Error() string {
	return fmt.Sprintf("permission set %q is not eligible for account %q (%s)", e.Query, e.AccountName, e.AccountID)
}

type alreadyActiveError struct {
	AccountID         string
	AccountName       string
	PermissionSetName string
	PermissionSetARN  string
}

func (e *alreadyActiveError) Error() string {
	label := e.PermissionSetName
	if label == "" {
		label = e.PermissionSetARN
	}
	return fmt.Sprintf("account %q (%s) and permission set %q are already active; end the active promotion before requesting again",
		e.AccountName, e.AccountID, label)
}

// requestResolver resolves command-line account and permission-set arguments
// against the caller's eligible pairs. When a pair is absent from the eligible
// options it consults the caller's active promotions so "not eligible" and
// "already active" stay distinct errors even though request-options subtracts
// active pairs.
type requestResolver struct {
	options []api.RequestOption
	client  *api.Client

	activeLoaded bool
	activeItems  []api.RequestSummary
}

func newRequestResolver(options []api.RequestOption, client *api.Client) *requestResolver {
	return &requestResolver{options: options, client: client}
}

func (r *requestResolver) active(ctx context.Context) []api.RequestSummary {
	if r.activeLoaded {
		return r.activeItems
	}
	r.activeLoaded = true
	if r.client == nil {
		return nil
	}
	page, err := r.client.ListRequests(ctx, "active", 100)
	if err != nil {
		return nil
	}
	for _, item := range page.Items {
		if item.Promotion != nil && item.Promotion.Status != "" && item.Promotion.Status != "active" {
			continue
		}
		r.activeItems = append(r.activeItems, item)
	}
	return r.activeItems
}

func (r *requestResolver) ResolveAccount(ctx context.Context, query string) (accountChoice, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return accountChoice{}, errors.New("account is required")
	}
	choice, err := matchAccount(accountsFromOptions(r.options), query)
	if err == nil {
		return choice, nil
	}
	if !errors.Is(err, errAccountNotFound) {
		return accountChoice{}, err
	}
	if active := r.active(ctx); len(active) > 0 {
		choice, err = matchAccount(accountsFromSummaries(active), query)
		if err == nil {
			return choice, nil
		}
		if !errors.Is(err, errAccountNotFound) {
			return accountChoice{}, err
		}
	}
	return accountChoice{}, fmt.Errorf("no eligible account matches %q; run `jitguard request` to see eligible accounts", query)
}

func (r *requestResolver) ResolvePermissionSet(ctx context.Context, account accountChoice, query string) (api.RequestOption, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return api.RequestOption{}, errors.New("permission set is required")
	}
	eligible := make([]api.RequestOption, 0)
	for _, option := range r.options {
		if option.AccountID == account.ID {
			eligible = append(eligible, option)
		}
	}
	option, err := matchPermissionSet(eligible, account, query)
	if err == nil {
		return option, nil
	}
	if !errors.Is(err, errPermissionSetNotFound) {
		return api.RequestOption{}, err
	}
	if active := r.active(ctx); len(active) > 0 {
		activeOptions := optionsFromActive(active, account.ID)
		activeOption, activeErr := matchPermissionSet(activeOptions, account, query)
		if activeErr == nil {
			return api.RequestOption{}, &alreadyActiveError{
				AccountID:         account.ID,
				AccountName:       account.Name,
				PermissionSetName: activeOption.PermissionSetName,
				PermissionSetARN:  activeOption.PermissionSetARN,
			}
		}
		if !errors.Is(activeErr, errPermissionSetNotFound) {
			return api.RequestOption{}, activeErr
		}
	}
	return api.RequestOption{}, &notEligibleError{Query: query, AccountID: account.ID, AccountName: account.Name}
}

func accountsFromOptions(options []api.RequestOption) []accountChoice {
	seen := map[string]bool{}
	accounts := make([]accountChoice, 0)
	for _, option := range options {
		if seen[option.AccountID] {
			continue
		}
		seen[option.AccountID] = true
		accounts = append(accounts, accountChoice{ID: option.AccountID, Name: option.AccountName})
	}
	return accounts
}

func accountsFromSummaries(items []api.RequestSummary) []accountChoice {
	seen := map[string]bool{}
	accounts := make([]accountChoice, 0)
	for _, item := range items {
		if seen[item.AccountID] {
			continue
		}
		seen[item.AccountID] = true
		name := item.AccountName
		if strings.TrimSpace(name) == "" {
			name = item.AccountID
		}
		accounts = append(accounts, accountChoice{ID: item.AccountID, Name: name})
	}
	return accounts
}

func optionsFromActive(items []api.RequestSummary, accountID string) []api.RequestOption {
	seen := map[string]bool{}
	options := make([]api.RequestOption, 0)
	for _, item := range items {
		if item.AccountID != accountID || seen[item.PermissionSetARN] {
			continue
		}
		seen[item.PermissionSetARN] = true
		options = append(options, api.RequestOption{
			AccountID:         item.AccountID,
			AccountName:       item.AccountName,
			PermissionSetARN:  item.PermissionSetARN,
			PermissionSetName: item.PermissionSetName,
		})
	}
	return options
}

func matchAccount(accounts []accountChoice, query string) (accountChoice, error) {
	for _, account := range accounts {
		if account.ID == query {
			return account, nil
		}
	}
	exact := make([]accountChoice, 0)
	for _, account := range accounts {
		if strings.EqualFold(account.Name, query) {
			exact = append(exact, account)
		}
	}
	switch len(exact) {
	case 1:
		return exact[0], nil
	case 0:
	default:
		return accountChoice{}, &ambiguousAccountError{Query: query, Candidates: exact}
	}
	lower := strings.ToLower(query)
	prefixed := make([]accountChoice, 0)
	for _, account := range accounts {
		if strings.HasPrefix(strings.ToLower(account.Name), lower) || strings.HasPrefix(strings.ToLower(account.ID), lower) {
			prefixed = append(prefixed, account)
		}
	}
	switch len(prefixed) {
	case 1:
		return prefixed[0], nil
	case 0:
		return accountChoice{}, errAccountNotFound
	default:
		return accountChoice{}, &ambiguousAccountError{Query: query, Candidates: prefixed}
	}
}

func matchPermissionSet(options []api.RequestOption, account accountChoice, query string) (api.RequestOption, error) {
	unique := make([]api.RequestOption, 0, len(options))
	seen := map[string]bool{}
	for _, option := range options {
		if seen[option.PermissionSetARN] {
			continue
		}
		seen[option.PermissionSetARN] = true
		unique = append(unique, option)
	}
	for _, option := range unique {
		if option.PermissionSetARN == query {
			return option, nil
		}
	}
	exact := make([]api.RequestOption, 0)
	for _, option := range unique {
		if strings.EqualFold(option.PermissionSetName, query) {
			exact = append(exact, option)
		}
	}
	switch len(exact) {
	case 1:
		return exact[0], nil
	case 0:
	default:
		return api.RequestOption{}, &ambiguousPermissionSetError{
			Query: query, AccountID: account.ID, AccountName: account.Name, Candidates: exact,
		}
	}
	lower := strings.ToLower(query)
	prefixed := make([]api.RequestOption, 0)
	for _, option := range unique {
		if strings.HasPrefix(strings.ToLower(option.PermissionSetName), lower) || strings.HasPrefix(strings.ToLower(option.PermissionSetARN), lower) {
			prefixed = append(prefixed, option)
		}
	}
	switch len(prefixed) {
	case 1:
		return prefixed[0], nil
	case 0:
		return api.RequestOption{}, errPermissionSetNotFound
	default:
		return api.RequestOption{}, &ambiguousPermissionSetError{
			Query: query, AccountID: account.ID, AccountName: account.Name, Candidates: prefixed,
		}
	}
}

func validateDurationForPair(seconds, maxSeconds int) error {
	if maxSeconds > 0 && seconds > maxSeconds {
		return &UsageError{Message: fmt.Sprintf("duration %s exceeds the maximum of %s for this account and permission set",
			duration.Format(seconds), duration.Format(maxSeconds))}
	}
	return nil
}
