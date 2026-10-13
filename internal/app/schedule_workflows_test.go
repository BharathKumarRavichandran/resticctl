package app

import (
	"path/filepath"

	"resticctl/internal/schedule"
	"testing"
)

func TestRenameScheduleMovesOnlyManagedMonitoringLog(t *testing.T) {
	configDir := t.TempDir()
	for _, managed := range []bool{false, true} {
		log := filepath.Join(configDir, "monitoring", "example", "backup.log")
		if !managed {
			log = filepath.Join(configDir, "external", "backup.log")
		}
		state := schedule.State{Profile: "example", Action: schedule.ActionBackup, Log: log}
		spec := renameScheduleSpec(configDir, "renamed", state)
		want := log
		if managed {
			want = filepath.Join(configDir, "monitoring", "renamed", "backup.log")
		}
		if spec.Log != want {
			t.Fatalf("log=%s want=%s", spec.Log, want)
		}
	}
}

func TestPreserveSchedulePolicyIncludesPath(t *testing.T) {
	state := schedule.State{EnvironmentPath: "recorded-path"}
	var spec schedule.Spec
	preserveSchedulePolicy(&spec, state)
	if spec.EnvironmentPath == nil || *spec.EnvironmentPath != "recorded-path" {
		t.Fatalf("PATH=%v", spec.EnvironmentPath)
	}
}
