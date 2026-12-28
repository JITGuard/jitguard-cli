package requestopts_test

import (
	"reflect"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requestopts"
)

func TestAccountsAreSortedAlphanumericallyCaseInsensitive(t *testing.T) {
	options := []api.RequestOption{
		{AccountID: "333333333333", AccountName: "zeta"},
		{AccountID: "111111111111", AccountName: "Beta"},
		{AccountID: "222222222222", AccountName: "alpha"},
		{AccountID: "444444444444", AccountName: ""},
		{AccountID: "111111111111", AccountName: "Beta"},
	}
	got := requestopts.Accounts(options)
	want := []requestopts.Account{
		{ID: "444444444444", Name: "444444444444"},
		{ID: "222222222222", Name: "alpha"},
		{ID: "111111111111", Name: "Beta"},
		{ID: "333333333333", Name: "zeta"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Accounts = %+v, want %+v", got, want)
	}
}

func TestAccountsTieBreakUsesID(t *testing.T) {
	options := []api.RequestOption{
		{AccountID: "222222222222", AccountName: "Shared"},
		{AccountID: "111111111111", AccountName: "shared"},
	}
	got := requestopts.Accounts(options)
	want := []requestopts.Account{
		{ID: "111111111111", Name: "shared"},
		{ID: "222222222222", Name: "Shared"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Accounts = %+v, want %+v", got, want)
	}
}

func TestPermissionSetsAreSortedAlphanumericallyPerAccount(t *testing.T) {
	options := []api.RequestOption{
		{AccountID: "111111111111", PermissionSetARN: "arn:viewer", PermissionSetName: "Viewer"},
		{AccountID: "222222222222", PermissionSetARN: "arn:other", PermissionSetName: "Other"},
		{AccountID: "111111111111", PermissionSetARN: "arn:audit", PermissionSetName: "audit"},
		{AccountID: "111111111111", PermissionSetARN: "arn:admin", PermissionSetName: "Admin"},
		{AccountID: "111111111111", PermissionSetARN: "arn:fallback", PermissionSetName: ""},
		{AccountID: "111111111111", PermissionSetARN: "arn:audit", PermissionSetName: "audit"},
	}
	got := requestopts.PermissionSets(options, "111111111111")
	want := []api.RequestOption{
		{AccountID: "111111111111", PermissionSetARN: "arn:admin", PermissionSetName: "Admin"},
		{AccountID: "111111111111", PermissionSetARN: "arn:fallback", PermissionSetName: ""},
		{AccountID: "111111111111", PermissionSetARN: "arn:audit", PermissionSetName: "audit"},
		{AccountID: "111111111111", PermissionSetARN: "arn:viewer", PermissionSetName: "Viewer"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PermissionSets = %+v, want %+v", got, want)
	}
}
