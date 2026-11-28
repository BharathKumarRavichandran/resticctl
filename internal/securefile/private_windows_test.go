//go:build windows

package securefile

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestOpenPrivateRequiresOwnerOnlyProtectedDACL(t *testing.T) {
	path, err := WriteTemporary(t.TempDir(), "credentials-*.json", []byte("secret"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer Remove(path)
	file, _, err := OpenPrivate(path, "credentials")
	if err != nil {
		t.Fatalf("owner-only DACL rejected: %v", err)
	}
	file.Close()

	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_READ,
		AccessMode:        windows.GRANT_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(everyone),
		},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if file, _, err := OpenPrivate(path, "credentials"); err == nil {
		file.Close()
		t.Fatal("credential file accessible by Everyone was accepted")
	}
}
