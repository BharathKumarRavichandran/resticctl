package restic

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"resticctl/internal/securefile"
)

func TestPasswordFileIsCopiedThroughCheckedHandle(t *testing.T) {
	source, err := securefile.WriteTemporary(t.TempDir(), "password-*", []byte("secret\n"), 0)
	if err != nil {
		t.Fatal(err)
	}
	path, temporary, err := preparePasswordFile(context.Background(), Config{PasswordFile: source})
	if err != nil {
		t.Fatal(err)
	}
	defer securefile.Remove(path)
	if !temporary || path == source {
		t.Fatalf("restic would read the configured path directly: %s", path)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "secret\n" {
		t.Fatalf("copied password = %q, %v", data, err)
	}
}

func TestPasswordFileMustStayPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not control Windows ACLs")
	}
	source := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(source, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(source, 0o644); err != nil {
		t.Fatal(err)
	}
	if path, _, err := preparePasswordFile(context.Background(), Config{PasswordFile: source}); err == nil {
		securefile.Remove(path)
		t.Fatal("password file readable by others was used")
	}
}
