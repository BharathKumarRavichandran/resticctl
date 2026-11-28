package schedule

import (
	"context"
	"os"
	"path/filepath"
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
