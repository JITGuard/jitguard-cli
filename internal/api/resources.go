package api

import (
	"fmt"
	"strings"
)

// AccountPermissionSet identifies an AWS account and SSO permission set pair.
type AccountPermissionSet struct {
	AccountID         string `json:"accountId"`
	AccountName       string `json:"accountName"`
	PermissionSetArn  string `json:"permissionSetArn"`
	PermissionSetName string `json:"permissionSetName"`
}

// AccountLabel formats the account name and id for display.
func (p AccountPermissionSet) AccountLabel() string {
	return formatNameAndID(p.AccountName, p.AccountID)
}

// PermissionSetLabel formats the permission set name and ARN for display.
func (p AccountPermissionSet) PermissionSetLabel() string {
	return formatNameAndID(p.PermissionSetName, p.PermissionSetArn)
}

func formatNameAndID(name, id string) string {
	name = strings.TrimSpace(name)
	id = strings.TrimSpace(id)
	switch {
	case name == "":
		return id
	case id == "" || name == id:
		return name
	default:
		return fmt.Sprintf("%s (%s)", name, id)
	}
}
