//go:build !windows

package restic

import (
	"os/exec"
	"testing"
)

func TestProcessActiveReportsExitedProcessAsInactive(t *testing.T) {
	command := exec.Command("true")
	if err := command.Run(); err != nil {
		t.Fatal(err)
	}
	active, err := processActive(command.Process.Pid)
	if err != nil || active {
		t.Fatalf("processActive(exited pid) = %v, %v; want false, nil", active, err)
	}
}
