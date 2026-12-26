package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/duration"
	"github.com/JITGuard/jitguard-cli/internal/requestopts"
)

var (
	errAccountNotFound       = errors.New("account not found")
	errPermissionSetNotFound = errors.New("permission set not found")
)

// requestIdentity bundles the account and permission-set identity shown for one request.
type requestIdentity struct {
	AccountID         string
	AccountName       string
	PermissionSetARN  string
	PermissionSetName string
}

func identityFromOption(option api.RequestOption) requestIdentity {
	return requestIdentity{
		AccountID:         option.AccountID,
		AccountName:       option.AccountName,
		PermissionSetARN:  option.PermissionSetARN,
		PermissionSetName: option.PermissionSetName,
	}
}

func identityFromDetail(detail *api.RequestDetail) requestIdentity {
	if detail == nil {
		return requestIdentity{}
	}
	return requestIdentity{
		AccountID:         detail.AccountID,
		AccountName:       detail.AccountName,
		PermissionSetARN:  detail.PermissionSetARN,
		PermissionSetName: detail.PermissionSetName,
	}
}

func (identity requestIdentity) withFallback(fallback requestIdentity) requestIdentity {
	if identity.AccountID == "" {
		identity.AccountID = fallback.AccountID
	}
	if identity.AccountName == "" {
		identity.AccountName = fallback.AccountName
	}
	if identity.PermissionSetARN == "" {
		identity.PermissionSetARN = fallback.PermissionSetARN
	}
	if identity.PermissionSetName == "" {
		identity.PermissionSetName = fallback.PermissionSetName
	}
	return identity
}

type ambiguousAccountError struct {
	Query      string
	Candidates []requestopts.Account
}

func (e *ambiguousAccountError) Error() string {
	names := make([]string, 0, len(e.Candidates))
	for _, candidate := range e.Candidates {
		names = append(names, fmt.Sprintf("%s (%s)", candidate.Name, candidate.ID))
	}
	return fmt.Sprintf("account %q is ambiguous; matches: %s", e.Query, strings.Join(names, ", "))
}

type ambiguousPermissionSetError struct {
	Query      string
	Account    requestopts.Account
	Candidates []api.RequestOption
}

func (e *ambiguousPermissionSetError) Error() string {
	candidates := make([]string, 0, len(e.Candidates))
	for _, candidate := range e.Candidates {
		candidates = append(candidates, fmt.Sprintf("%s (%s)", candidate.PermissionSetName, candidate.PermissionSetARN))
	}
	return fmt.Sprintf("permission set %q is ambiguous for account %q (%s); matches: %s",
		e.Query, e.Account.Name, e.Account.ID, strings.Join(candidates, ", "))
}

type notEligibleError struct {
	Query   string
	Account requestopts.Account
}

func (e *notEligibleError) Error() string {
	return fmt.Sprintf("permission set %q is not eligible for account %q (%s)", e.Query, e.Account.Name, e.Account.ID)
}

type alreadyActiveError struct {
	Identity requestIdentity
}

func (e *alreadyActiveError) Error() string {
	label := e.Identity.PermissionSetName
	if label == "" {
		label = e.Identity.PermissionSetARN
	}
	return fmt.Sprintf("account %q (%s) and permission set %q are already active; end the active promotion before requesting again",
		e.Identity.AccountName, e.Identity.AccountID, label)
}

// requestResolver resolves CLI arguments against eligible pairs and active promotions.
type requestResolver struct {
	options []api.RequestOption
	client  *api.Client

	activeLoaded bool
	activeItems  []api.RequestSummary
	activeErr    error
}

func newRequestResolver(options []api.RequestOption, client *api.Client) *requestResolver {
	return &requestResolver{options: options, client: client}
}

func (r *requestResolver) active(ctx context.Context) ([]api.RequestSummary, error) {
	if r.activeLoaded {
		return r.activeItems, r.activeErr
	}
	r.activeLoaded = true
	if r.client == nil {
		return nil, nil
	}
	page, err := r.client.ListRequests(ctx, api.RequestStatusActive, 100)
	if err != nil {
		r.activeErr = fmt.Errorf("could not check active promotions: %w", err)
		return nil, r.activeErr
	}
	for _, item := range page.Items {
		if item.Promotion != nil && item.Promotion.Status != "" && item.Promotion.Status != api.RequestStatusActive {
			continue
		}
		r.activeItems = append(r.activeItems, item)
	}
	return r.activeItems, nil
}

func (r *requestResolver) ResolveAccount(ctx context.Context, query string) (requestopts.Account, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return requestopts.Account{}, errors.New("account is required")
	}
	choice, err := matchAccount(requestopts.Accounts(r.options), query)
	if err == nil {
		return choice, nil
	}
	if !errors.Is(err, errAccountNotFound) {
		return requestopts.Account{}, err
	}
	active, activeErr := r.active(ctx)
	if activeErr != nil {
		return requestopts.Account{}, activeErr
	}
	if len(active) > 0 {
		choice, err = matchAccount(requestopts.AccountsFromSummaries(active), query)
		if err == nil {
			return choice, nil
		}
		if !errors.Is(err, errAccountNotFound) {
			return requestopts.Account{}, err
		}
	}
	return requestopts.Account{}, fmt.Errorf("no eligible account matches %q; run `jitguard request` to see eligible accounts", query)
}

func (r *requestResolver) ResolvePermissionSet(ctx context.Context, account requestopts.Account, query string) (api.RequestOption, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return api.RequestOption{}, errors.New("permission set is required")
	}
	option, err := matchPermissionSet(requestopts.PermissionSets(r.options, account.ID), account, query)
	if err == nil {
		return option, nil
	}
	if !errors.Is(err, errPermissionSetNotFound) {
		return api.RequestOption{}, err
	}
	active, activeErr := r.active(ctx)
	if activeErr != nil {
		return api.RequestOption{}, activeErr
	}
	if len(active) > 0 {
		activeOptions := requestopts.PermissionSets(requestopts.FromSummaries(active), account.ID)
		activeOption, matchErr := matchPermissionSet(activeOptions, account, query)
		if matchErr == nil {
			return api.RequestOption{}, &alreadyActiveError{Identity: identityFromOption(activeOption)}
		}
		if !errors.Is(matchErr, errPermissionSetNotFound) {
			return api.RequestOption{}, matchErr
		}
	}
	return api.RequestOption{}, &notEligibleError{Query: query, Account: account}
}

func matchAccount(accounts []requestopts.Account, query string) (requestopts.Account, error) {
	return matchCandidate(accounts, query,
		func(account requestopts.Account) string { return account.ID },
		func(account requestopts.Account) bool { return strings.EqualFold(account.Name, query) },
		func(account requestopts.Account, lower string) bool {
			return strings.HasPrefix(strings.ToLower(account.Name), lower) ||
				strings.HasPrefix(strings.ToLower(account.ID), lower)
		},
		func(matches []requestopts.Account) error {
			return &ambiguousAccountError{Query: query, Candidates: matches}
		},
		errAccountNotFound,
	)
}

func matchPermissionSet(options []api.RequestOption, account requestopts.Account, query string) (api.RequestOption, error) {
	return matchCandidate(options, query,
		func(option api.RequestOption) string { return option.PermissionSetARN },
		func(option api.RequestOption) bool { return strings.EqualFold(option.PermissionSetName, query) },
		func(option api.RequestOption, lower string) bool {
			return strings.HasPrefix(strings.ToLower(option.PermissionSetName), lower) ||
				strings.HasPrefix(strings.ToLower(option.PermissionSetARN), lower)
		},
		func(matches []api.RequestOption) error {
			return &ambiguousPermissionSetError{Query: query, Account: account, Candidates: matches}
		},
		errPermissionSetNotFound,
	)
}

func matchCandidate[T any](
	items []T,
	query string,
	identifier func(T) string,
	exactName func(T) bool,
	prefix func(T, string) bool,
	ambiguous func([]T) error,
	notFound error,
) (T, error) {
	var zero T
	for _, item := range items {
		if identifier(item) == query {
			return item, nil
		}
	}
	exact := make([]T, 0)
	for _, item := range items {
		if exactName(item) {
			exact = append(exact, item)
		}
	}
	switch len(exact) {
	case 1:
		return exact[0], nil
	case 0:
	default:
		return zero, ambiguous(exact)
	}
	lower := strings.ToLower(query)
	prefixed := make([]T, 0)
	for _, item := range items {
		if prefix(item, lower) {
			prefixed = append(prefixed, item)
		}
	}
	switch len(prefixed) {
	case 1:
		return prefixed[0], nil
	case 0:
		return zero, notFound
	default:
		return zero, ambiguous(prefixed)
	}
}

func validateDurationForPair(seconds, maxSeconds int) error {
	if maxSeconds > 0 && seconds > maxSeconds {
		return &UsageError{Message: fmt.Sprintf("duration %s exceeds the maximum of %s for this account and permission set",
			duration.Format(seconds), duration.Format(maxSeconds))}
	}
	return nil
}
