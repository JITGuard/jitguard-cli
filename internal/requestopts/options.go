// Package requestopts groups eligible request options without changing their order.
package requestopts

import (
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

// Account is one distinct account offered by request options or active requests.
type Account struct {
	ID   string
	Name string
}

// Accounts returns distinct accounts from options in first-seen order.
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
	return accounts
}

// PermissionSets returns distinct pairs for accountID in first-seen order.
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
			permissionSetName = item.PermissionSetArn
		}
		options = append(options, api.RequestOption{
			AccountID:         item.AccountID,
			AccountName:       accountName,
			PermissionSetARN:  item.PermissionSetArn,
			PermissionSetName: permissionSetName,
		})
	}
	return options
}

// AccountsFromSummaries returns distinct accounts from summaries in first-seen order.
func AccountsFromSummaries(items []api.RequestSummary) []Account {
	return Accounts(FromSummaries(items))
}
