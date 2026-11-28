//go:build !windows

package securefile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMakePrivateDirAcceptsSymlinkedRoot(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "dotfiles-config")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "config")
	if err := os.Symlink(target, root); err != nil {
		t.Fatal(err)
	}
	if err := MakePrivateDir(root, filepath.Join(root, "profiles")); err != nil {
		t.Fatalf("MakePrivateDir with symlinked root: %v", err)
	}
}
