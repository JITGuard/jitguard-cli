//go:build windows

package credstore

import (
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"
)

func isWindows() bool { return true }

// secureFile replaces the file's DACL with a protected ACE granting full
// control only to the current user, so no inherited ACEs apply.
func secureFile(path string) error {
	return restrictToCurrentUser(path)
}

func secureDir(path string) error {
	return restrictToCurrentUser(path)
}

func restrictToCurrentUser(path string) error {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("read current user for ACL: %w", err)
	}
	sid := user.User.Sid

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(sid)

	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}, nil)
	if err != nil {
		return fmt.Errorf("build user-only ACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		acl,
		nil,
	); err != nil {
		return fmt.Errorf("apply user-only ACL: %w", err)
	}
	return nil
}
