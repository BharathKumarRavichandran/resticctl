//go:build windows

package securefile

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows has no FIFOs reachable through a file path, so a plain open cannot block.
func openNonBlocking(path string) (*os.File, error) { return os.Open(path) }

// OwnerOnly reports whether only the current user can access the opened file.
func OwnerOnly(file *os.File, _ os.FileInfo, path, label string) error {
	descriptor, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("cannot inspect %s file ACL %s: %w", label, path, err)
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return fmt.Errorf("cannot inspect owner of %s file %s: %w", label, path, err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("cannot determine current Windows user: %w", err)
	}
	if !windows.EqualSid(owner, user.User.Sid) {
		return fmt.Errorf("%s file is not owned by the current user: %s", label, path)
	}
	control, _, err := descriptor.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return fmt.Errorf("%s file ACL must not inherit access: %s", label, path)
	}
	dacl, defaulted, err := descriptor.DACL()
	if err != nil || dacl == nil || defaulted || dacl.AceCount != 1 {
		return fmt.Errorf("%s file must grant access only to its owner: %s", label, path)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return fmt.Errorf("%s file must have an owner-only allow ACL: %s", label, path)
	}
	aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !windows.EqualSid(aceSID, user.User.Sid) {
		return fmt.Errorf("%s file is accessible by another Windows principal: %s", label, path)
	}
	return nil
}
