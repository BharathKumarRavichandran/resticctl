package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"resticctl/internal/configlock"
	"resticctl/internal/profile"
)

func TestRenameHonorsLocksOfReferencingFiles(t *testing.T) {
	for _, test := range []struct{ name, lockedFile string }{
		{"child profile", filepath.Join("profiles", "child.json")},
		{"group", filepath.Join("groups", "daily.json")},
	} {
		t.Run(test.name, func(t *testing.T) {
			configDir := t.TempDir()
			profilesDir := profile.Dir(configDir)
			writeRenameTestFile(t, filepath.Join(profilesDir, "old.json"), `{"repository":"repo","backup_paths":["."],"credentials":{"password":{"command":["unused"]}}}`)
			writeRenameTestFile(t, filepath.Join(profilesDir, "child.json"), `{"parent":"old","credentials":{"password":{"command":["unused"]}}}`)
			writeRenameTestFile(t, filepath.Join(configDir, "groups", "daily.json"), `{"name":"daily","profiles":["old"]}`)
			locked := filepath.Join(configDir, test.lockedFile)
			before, err := os.ReadFile(locked)
			if err != nil {
				t.Fatal(err)
			}
			var renameErr error
			if err := configlock.With(locked+".lock", func() error {
				_, renameErr = RenameProfile(context.Background(), configDir, "old", "new", false)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if !errors.Is(renameErr, configlock.ErrLocked) {
				t.Fatalf("rename error = %v, want ErrLocked", renameErr)
			}
			if after, _ := os.ReadFile(locked); string(after) != string(before) {
				t.Fatalf("rename rewrote locked %s:\n%s", test.lockedFile, after)
			}
			if _, err := os.Stat(filepath.Join(profilesDir, "old.json")); err != nil {
				t.Fatalf("rename moved the profile despite the lock: %v", err)
			}
			if _, err := RenameProfile(context.Background(), configDir, "old", "new", false); err != nil {
				t.Fatalf("rename after the lock was released: %v", err)
			}
		})
	}
}
