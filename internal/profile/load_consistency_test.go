package profile

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestListOmitsCaseVariedOverlayNames(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"home.json", "home.Private.json", "old.Credentials.json"} {
		writePrivate(t, filepath.Join(directory, name), `{}`)
	}
	names, err := List(directory)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"home"}) {
		t.Fatalf("List = %q", names)
	}
}

func TestWriteScheduleRejectsFoldedDuplicateKeys(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "home.json")
	original := `{"repository":"local:x","credentials":{"password":{"command":["x"]}},"backup_paths":["."],
	  "schedule":{"cron":"@daily","backend":"auto"},"Schedule":{"cron":"@weekly","backend":"auto"}}`
	writePrivate(t, path, original)
	if _, err := WriteBackupSchedule(directory, "home", Schedule{Cron: "@hourly", Backend: "auto"}); err == nil {
		t.Fatal("WriteBackupSchedule accepted a profile with duplicate keys")
	}
	if data, _ := os.ReadFile(path); string(data) != original {
		t.Fatalf("profile changed:\n%s", data)
	}
}

func TestMonitoringLogsDoNotInheritDefaultDestination(t *testing.T) {
	directory := t.TempDir()
	profileJSON := func(logs string) string {
		return `{"repository":"local:x","credentials":{"password":{"command":["x"]}},"backup_paths":["."],"monitoring":{` + logs + `}}`
	}
	writePrivate(t, filepath.Join(directory, "pathless.json"), profileJSON(`"logs":[{"type":"file"}]`))
	if _, err := Load(directory, "pathless"); err == nil {
		t.Fatal("file log without a path was accepted")
	}
	writePrivate(t, filepath.Join(directory, "console.json"), profileJSON(`"logs":[{"type":"console"}]`))
	loaded, err := Load(directory, "console")
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Monitoring.Logs; len(got) != 1 || got[0].Path != "" {
		t.Fatalf("console logs = %#v", got)
	}
	writePrivate(t, filepath.Join(directory, "default.json"), profileJSON(``))
	if loaded, err = Load(directory, "default"); err != nil {
		t.Fatal(err)
	}
	if got := loaded.Monitoring.Logs; len(got) != 1 || got[0].Type != "file" || filepath.Base(got[0].Path) != "events.jsonl" {
		t.Fatalf("default logs = %#v", got)
	}
	writePrivate(t, filepath.Join(directory, "none.json"), profileJSON(`"logs":[]`))
	if loaded, err = Load(directory, "none"); err != nil {
		t.Fatal(err)
	}
	if len(loaded.Monitoring.Logs) != 0 {
		t.Fatalf("explicitly empty logs = %#v", loaded.Monitoring.Logs)
	}
}
