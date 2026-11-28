//go:build !windows

package hostpolicy

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"resticctl/internal/profile"
)

func TestSystemProbeReportsExitedProcessInactive(t *testing.T) {
	command := exec.Command("true")
	if err := command.Run(); err != nil {
		t.Fatal(err)
	}
	active, err := systemProbe{}.ProcessActive(command.Process.Pid)
	if err != nil || active {
		t.Fatalf("ProcessActive(exited pid %d) = %v, %v; want false, nil", command.Process.Pid, active, err)
	}
}

func TestStaleLockOfExitedProcessIsCleared(t *testing.T) {
	command := exec.Command("true")
	if err := command.Run(); err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "run.lock")
	record, _ := json.Marshal(lockRecord{PID: command.Process.Pid, Hostname: host, Created: time.Now().Add(-time.Hour).UTC(), Token: "old"})
	if err := os.WriteFile(path, record, 0o600); err != nil {
		t.Fatal(err)
	}
	ran := false
	policy := profile.Runtime{Lock: &profile.RuntimeLock{Path: path, Mode: "fail", Stale: "clear", StaleAfter: "1m"}}
	err = Runner{Probe: systemProbe{}, Now: time.Now}.Run(context.Background(), policy, false, false, func(context.Context) error { ran = true; return nil })
	if err != nil || !ran {
		t.Fatalf("Run with stale lock of exited pid: ran=%v err=%v", ran, err)
	}
}
