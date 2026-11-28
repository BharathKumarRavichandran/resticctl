//go:build !windows

package restic

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCancellationLetsResticReleaseRepositoryLock(t *testing.T) {
	directory := t.TempDir()
	lock := filepath.Join(directory, "repository.lock")
	ready := filepath.Join(directory, "ready")
	script := filepath.Join(directory, "restic")
	body := "#!/bin/sh\n" +
		"trap 'rm -f \"" + lock + "\"; exit 130' INT TERM\n" +
		"touch \"" + lock + "\" \"" + ready + "\"\n" +
		"while :; do sleep 0.05; done\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	client := &Client{executable: script, stdout: io.Discard, stderr: io.Discard}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, Config{Repository: "/repo", PasswordValue: "secret"}, []string{"backup"}, "")
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake restic did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v", err)
	}
	if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restic was killed before releasing its repository lock (lock stat err = %v)", err)
	}
}
