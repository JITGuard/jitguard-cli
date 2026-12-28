// Package requestopts groups eligible request options into deterministic,
// alphabetically sorted lists for display, resolution and completion.
package requestopts

import (
	"cmp"
	"slices"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

// Account is one distinct account offered by request options or active requests.
type Account struct {
	ID   string
	Name string
}

// Accounts returns distinct accounts from options sorted alphanumerically by
// display name, case-insensitively, with account ID as the tie-breaker.
func Accounts(options []api.RequestOption) []Account {
	seen := make(map[string]bool, len(options))
	accounts := make([]Account, 0)
	for _, option := range options {
		if seen[option.AccountID] {
			continue
		}
		seen[option.AccountID] = true
		name := option.AccountName
		if strings.TrimSpace(name) == "" {
			name = option.AccountID
		}
		accounts = append(accounts, Account{ID: option.AccountID, Name: name})
	}
	slices.SortFunc(accounts, func(a, b Account) int {
		if order := compareFold(a.Name, b.Name); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return accounts
}

// PermissionSets returns distinct pairs for accountID sorted alphanumerically
// by display name, case-insensitively, with ARN as the tie-breaker.
func PermissionSets(options []api.RequestOption, accountID string) []api.RequestOption {
	seen := make(map[string]bool)
	result := make([]api.RequestOption, 0)
	for _, option := range options {
		if option.AccountID != accountID || seen[option.PermissionSetARN] {
			continue
		}
		seen[option.PermissionSetARN] = true
		result = append(result, option)
	}
	slices.SortFunc(result, func(a, b api.RequestOption) int {
		if order := compareFold(permissionSetSortName(a), permissionSetSortName(b)); order != 0 {
			return order
		}
		return strings.Compare(a.PermissionSetARN, b.PermissionSetARN)
	})
	return result
}

// FromSummaries turns request summaries into request options with id fallbacks.
func FromSummaries(items []api.RequestSummary) []api.RequestOption {
	options := make([]api.RequestOption, 0, len(items))
	for _, item := range items {
		accountName := item.AccountName
		if strings.TrimSpace(accountName) == "" {
			accountName = item.AccountID
		}
		permissionSetName := item.PermissionSetName
		if strings.TrimSpace(permissionSetName) == "" {
			permissionSetName = item.PermissionSetARN
		}
		options = append(options, api.RequestOption{
			AccountID:         item.AccountID,
			AccountName:       accountName,
			PermissionSetARN:  item.PermissionSetARN,
			PermissionSetName: permissionSetName,
		})
	}
	return options
}

// AccountsFromSummaries returns distinct accounts from summaries sorted
// alphanumerically.
func AccountsFromSummaries(items []api.RequestSummary) []Account {
	return Accounts(FromSummaries(items))
}

func permissionSetSortName(option api.RequestOption) string {
	if name := strings.TrimSpace(option.PermissionSetName); name != "" {
		return name
	}
	return option.PermissionSetARN
}

func compareFold(a, b string) int {
	return cmp.Compare(strings.ToLower(a), strings.ToLower(b))
}
