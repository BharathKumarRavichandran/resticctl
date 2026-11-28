//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBrokenStdoutPipeRemovesTemporaryPasswordFile(t *testing.T) {
	if os.Getenv("GO_WANT_RESTICCTL_MAIN") == "1" {
		os.Args = append([]string{"resticctl"}, os.Args[len(os.Args)-4:]...)
		os.Exit(run())
	}
	directory := t.TempDir()
	temporary := filepath.Join(directory, "tmp")
	configDir := filepath.Join(directory, "config")
	fakeRestic := filepath.Join(directory, "restic")
	profiles := filepath.Join(configDir, "profiles")
	started := filepath.Join(directory, "restic-started")
	for _, path := range []string{temporary, configDir, profiles} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(fakeRestic, []byte("#!/bin/sh\ntouch '"+started+"'\nexec yes snapshot\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	profile := `{"repository":"local:/repository","credentials":{"password":{"value":"secret"}}}`
	if err := os.WriteFile(filepath.Join(profiles, "home.json"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(os.Args[0], "-test.run=^TestBrokenStdoutPipeRemovesTemporaryPasswordFile$", "--", "--config-dir", configDir, "snapshots", "home")
	command.Env = append(os.Environ(), "GO_WANT_RESTICCTL_MAIN=1", "TMPDIR="+temporary, "RESTICCTL_RESTIC_COMMAND="+fakeRestic)
	command.Stdout = writer
	var stderr strings.Builder
	command.Stderr = &stderr
	reader.Close()
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	waitErr := command.Wait()
	leftovers, err := filepath.Glob(filepath.Join(temporary, "resticctl-password-*"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatalf("restic never started (exit: %v, stderr: %s)", waitErr, stderr.String())
	}
	if len(leftovers) != 0 {
		t.Fatalf("password file left after broken stdout (exit: %v, stderr: %s): %v", waitErr, stderr.String(), leftovers)
	}
}

func TestRepeatedInterruptWaitsForResticAndCleanup(t *testing.T) {
	if os.Getenv("GO_WANT_RESTICCTL_MAIN") == "1" {
		os.Args = append([]string{"resticctl"}, os.Args[len(os.Args)-4:]...)
		os.Exit(run())
	}
	directory := t.TempDir()
	temporary := filepath.Join(directory, "tmp")
	configDir := filepath.Join(directory, "config")
	profiles := filepath.Join(configDir, "profiles")
	for _, path := range []string{temporary, configDir, profiles} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	started := filepath.Join(directory, "restic-started")
	released := filepath.Join(directory, "restic-released")
	fakeRestic := filepath.Join(directory, "restic")
	script := "#!/bin/sh\ntrap 'sleep 1; touch \"" + released + "\"; exit 130' INT\ntouch \"" + started + "\"\nwhile :; do sleep 0.05; done\n"
	if err := os.WriteFile(fakeRestic, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	profile := `{"repository":"local:/repository","credentials":{"password":{"value":"secret"}}}`
	if err := os.WriteFile(filepath.Join(profiles, "home.json"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(os.Args[0], "-test.run=^TestRepeatedInterruptWaitsForResticAndCleanup$", "--", "--config-dir", configDir, "snapshots", "home")
	command.Env = append(os.Environ(), "GO_WANT_RESTICCTL_MAIN=1", "TMPDIR="+temporary, "RESTICCTL_RESTIC_COMMAND="+fakeRestic)
	var stderr strings.Builder
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = command.Process.Kill()
			t.Fatalf("restic never started: %s", stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	for range 2 {
		if err := command.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = command.Wait()
	if code := command.ProcessState.ExitCode(); code != 130 {
		t.Fatalf("exit code = %d, stderr: %s", code, stderr.String())
	}
	if _, err := os.Stat(released); err != nil {
		t.Fatalf("resticctl exited before restic finished its interrupt handler: %v", err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(temporary, "resticctl-password-*")); len(leftovers) != 0 {
		t.Fatalf("password files left after interrupt: %v", leftovers)
	}
}
