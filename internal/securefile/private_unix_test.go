//go:build !windows

package securefile

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReadPrivateRejectsOversizedSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, make([]byte, 11), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPrivate(path, "secret", 10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ReadPrivate error = %v, want ErrTooLarge", err)
	}
}

func TestReadPrivateRejectsGroupReadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("secret"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPrivate(path, "secret", 10); err == nil {
		t.Fatal("group-readable secret was read")
	}
}

func TestOpenRegularRejectsFIFOWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ReadPrivate(path, "secret", 10)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO was accepted as a secret file")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opening a FIFO blocked waiting for a writer")
	}
}

func TestOpenRegularKeepsNotExist(t *testing.T) {
	if _, _, err := OpenRegular(filepath.Join(t.TempDir(), "missing"), "secret"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error = %v, want os.ErrNotExist", err)
	}
}
