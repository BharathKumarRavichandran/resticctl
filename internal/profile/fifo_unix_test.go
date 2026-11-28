//go:build !windows

package profile

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLoadRejectsFIFOPasswordFileWithoutBlocking(t *testing.T) {
	directory := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(directory, "password"), 0o600); err != nil {
		t.Fatal(err)
	}
	writePrivate(t, filepath.Join(directory, "home.json"), `{"repository":"local:x","backup_paths":["."],"credentials":{"password":{"file":"password"}}}`)
	done := make(chan error, 1)
	go func() {
		_, err := Load(directory, "home")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO password file was accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked opening a FIFO password file")
	}
}
