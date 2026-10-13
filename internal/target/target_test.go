package target

import (
	"path/filepath"
	"testing"
)

func TestStateIdentitiesPreserveLegacyEncoding(t *testing.T) {
	for _, test := range []struct {
		target         Target
		key, directory string
	}{
		{ForProfile("daily"), "daily", filepath.Join("profiles", "daily")},
		{ForGroup("daily"), "group+daily", filepath.Join("groups", "daily")},
		{ForCopy("daily", "offsite"), "daily+copy+offsite", filepath.Join("profiles", "daily", "copies", "offsite")},
	} {
		resolved, err := ParseKey(test.key)
		if err != nil || resolved != test.target || resolved.Key() != test.key || resolved.Directory() != test.directory {
			t.Fatalf("key=%q target=%+v error=%v", test.key, resolved, err)
		}
	}
}

func TestTargetRejectsUnsafeAndMalformedIdentities(t *testing.T) {
	for _, key := range []string{"", "../profile", "group+../profile", "group+", "profile+copy+", "+copy+target", "profile+copy+target+copy+extra", "group+name+copy+target", "NUL", "group+CON.txt", "profile+copy+LPT1", "profile+copy+other/target", "profile+copy+other\\target"} {
		t.Run(key, func(t *testing.T) {
			if _, err := ParseKey(key); err == nil {
				t.Fatalf("accepted unsafe key %q", key)
			}
		})
	}
	for _, identity := range []Target{{Kind: "unknown", Name: "name"}, {Kind: Group, Name: "name", Profile: "profile"}, ForCopy("../profile", "name")} {
		if err := identity.Validate(); err == nil {
			t.Fatalf("accepted invalid identity %+v", identity)
		}
	}
}
