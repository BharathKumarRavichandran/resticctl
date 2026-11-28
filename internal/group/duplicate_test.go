package group

import (
	"strings"
	"testing"
)

func TestLoadRejectsNestedDuplicateScheduleKeys(t *testing.T) {
	directory := t.TempDir()
	writeGroup(t, directory, "daily", `{"profiles":["home"],"schedules":{"backup":{"cron":"daily"},"backup":{"cron":"hourly"}}}`)
	configured, err := Load(directory, "daily")
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("Load error = %v; schedules = %#v", err, configured.Schedules)
	}
}

func TestLoadRejectsUnicodeFoldedDuplicateField(t *testing.T) {
	directory := t.TempDir()
	writeGroup(t, directory, "daily", `{"profiles":["home"],"profile\u017f":["databases"]}`)
	configured, err := Load(directory, "daily")
	if err == nil {
		t.Fatalf("duplicate profiles key accepted; profiles = %v", configured.Profiles)
	}
}
