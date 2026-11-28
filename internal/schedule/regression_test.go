package schedule

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRemoveCronFileScheduleAfterFileWasDeleted(t *testing.T) {
	directory := t.TempDir()
	manager := NewManager(WithPlatform("linux", 1000), WithExecutor(&fakeExecutor{}))
	cronFile := filepath.Join(directory, "resticctl.cron")
	spec := Spec{Name: "home", Action: ActionBackup, ConfigDir: directory, Executable: filepath.Join(directory, "resticctl"),
		Backend: BackendCron, Expressions: []string{"0 2 * * *"}, CronFile: cronFile, Enabled: true, Start: true}
	if _, err := manager.InstallSpec(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cronFile); err != nil {
		t.Fatal(err)
	}
	if err := manager.Remove(context.Background(), directory, "home"); err != nil {
		t.Fatalf("removing a schedule whose crontab file is already gone failed: %v", err)
	}
	if _, err := Load(directory, "home"); err == nil {
		t.Fatal("schedule state remains after removal")
	}
}

func TestSystemdGroupUnitNameIsValid(t *testing.T) {
	directory := t.TempDir()
	manager := NewManager(WithPlatform("linux", 1000), WithExecutor(&fakeExecutor{}),
		WithSystemdDirs(filepath.Join(directory, "user"), filepath.Join(directory, "system")))
	state, err := manager.InstallSpec(context.Background(), Spec{Name: "nightly", TargetType: TargetGroup, Action: ActionBackup,
		ConfigDir: directory, Executable: filepath.Join(directory, "resticctl"), Backend: BackendSystemd,
		Expressions: []string{"0 2 * * *"}, Enabled: true, Start: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	// systemd.unit(5): unit name prefixes may contain only ASCII letters, digits, ":", "-", "_", ".", and "\".
	valid := regexp.MustCompile(`^[A-Za-z0-9:_.\\-]+\.timer$`)
	if unit := filepath.Base(state.JobFile); !valid.MatchString(unit) {
		t.Fatalf("systemd unit name %q contains characters systemd rejects", unit)
	}
}

func TestSystemCronFileRejectsUserWithWhitespace(t *testing.T) {
	directory := t.TempDir()
	noPath := ""
	manager := NewManager(WithPlatform("linux", 1000), WithExecutor(&fakeExecutor{}))
	state, err := manager.InstallSpec(context.Background(), Spec{Name: "home", Action: ActionBackup, ConfigDir: directory,
		Executable: filepath.Join(directory, "resticctl"), Backend: BackendCron, Expressions: []string{"0 2 * * *"},
		CronFile: filepath.Join(directory, "system.cron"), Permission: PermissionSystem,
		User: "root /bin/sh -c id #", EnvironmentPath: &noPath, Enabled: true, Start: true, DryRun: true})
	if err == nil {
		for _, line := range strings.Split(state.Rendered, "\n") {
			if strings.HasPrefix(line, "0 2 * * *") {
				t.Fatalf("user column injected a command into the system crontab: %q", line)
			}
		}
	}
}
