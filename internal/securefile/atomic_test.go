package securefile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteAtomicCreatesAndReplacesPrivateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	for _, content := range []string{"first", "second"} {
		if err := WriteAtomic(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != content {
			t.Fatalf("content = %q, want %q", data, content)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %o, want 600", info.Mode().Perm())
		}
	}
}

func TestWriteAtomicCleansTemporaryFileWhenReplacementFails(t *testing.T) {
	directory := t.TempDir()
	destination := filepath.Join(directory, "existing-directory")
	if err := os.Mkdir(destination, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(destination, []byte("secret")); err == nil {
		t.Fatal("replacing a directory succeeded")
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "existing-directory" || !entries[0].IsDir() {
		t.Fatalf("failed replacement left temporary data or changed destination: %v", entries)
	}
}

func TestWriteAtomicReportsUnsyncedDirectoryAsReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	original := syncDirectory
	syncDirectory = func(string) error { return errors.New("input/output error") }
	t.Cleanup(func() { syncDirectory = original })
	err := WriteAtomic(path, []byte("new"))
	if err == nil || !strings.Contains(err.Error(), "replaced "+path) {
		t.Fatalf("error = %v, want it to say the file was replaced", err)
	}
	if data, readErr := os.ReadFile(path); readErr != nil || string(data) != "new" {
		t.Fatalf("content = %q, %v", data, readErr)
	}
}
