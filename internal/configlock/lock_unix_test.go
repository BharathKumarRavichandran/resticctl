//go:build !windows

package configlock

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWithRejectsSymlinkedLock(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "elsewhere")
	lock := filepath.Join(directory, "profile.json.lock")
	if err := os.Symlink(target, lock); err != nil {
		t.Fatal(err)
	}
	ran := false
	if err := With(lock, func() error { ran = true; return nil }); err == nil || ran {
		t.Fatalf("symlinked lock accepted: err=%v ran=%t", err, ran)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("lock created the symlink target: %v", err)
	}
}
