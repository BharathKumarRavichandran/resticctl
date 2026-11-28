package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"resticctl/internal/configlock"
	"resticctl/internal/profile"
)

func TestRenameRelabelsExplicitMonitoringOutputs(t *testing.T) {
	configDir := t.TempDir()
	outputs := t.TempDir()
	metricsPath := filepath.Join(outputs, "node.prom")
	statusPath := filepath.Join(outputs, "status.json")
	data, err := json.Marshal(map[string]any{
		"repository": "repo", "backup_paths": []string{"."}, "credentials": map[string]any{"password": map[string]any{"value": "secret"}},
		"monitoring": map[string]any{"status_file": statusPath, "prometheus_textfile": metricsPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeRenameTestFile(t, filepath.Join(profile.Dir(configDir), "old.json"), string(data))
	writeRenameTestFile(t, metricsPath, "# TYPE resticctl_run_success gauge\n"+
		"resticctl_run_success{profile=\"old\",command=\"backup\"} 1\n"+
		"resticctl_run_success{profile=\"new\",command=\"backup\"} 0\n"+
		"resticctl_run_success{profile=\"other\",command=\"backup\"} 1\n"+
		"node_custom{profile=\"old\",command=\"backup\"} 7\n")
	writeRenameTestFile(t, statusPath, `{"profile":"old","target_type":"profile","target_name":"old"}`)

	if _, err := RenameProfile(context.Background(), configDir, "old", "new", false); err != nil {
		t.Fatal(err)
	}
	metrics, err := os.ReadFile(metricsPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "# TYPE resticctl_run_success gauge\n" +
		"resticctl_run_success{profile=\"new\",command=\"backup\"} 1\n" +
		"resticctl_run_success{profile=\"other\",command=\"backup\"} 1\n" +
		"node_custom{profile=\"old\",command=\"backup\"} 7\n"
	if string(metrics) != want {
		t.Fatalf("textfile =\n%s\nwant\n%s", metrics, want)
	}
	assertRenameJSONField(t, statusPath, "profile", "new")
	assertRenameJSONField(t, statusPath, "target_name", "new")
	loaded, err := profile.Load(profile.Dir(configDir), "new")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Monitoring.PrometheusTextfile != metricsPath || loaded.Monitoring.StatusFile != statusPath {
		t.Fatalf("explicit outputs moved: %+v", loaded.Monitoring)
	}
}

func TestRenameWaitsForExplicitTextfileLock(t *testing.T) {
	configDir := t.TempDir()
	metricsPath := filepath.Join(t.TempDir(), "node.prom")
	data, err := json.Marshal(map[string]any{
		"repository": "repo", "backup_paths": []string{"."}, "credentials": map[string]any{"password": map[string]any{"value": "secret"}},
		"monitoring": map[string]any{"prometheus_textfile": metricsPath},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeRenameTestFile(t, filepath.Join(profile.Dir(configDir), "old.json"), string(data))
	writeRenameTestFile(t, metricsPath, "resticctl_run_success{profile=\"old\",command=\"backup\"} 1\n")
	var renameErr error
	if err := configlock.With(metricsPath+".lock", func() error {
		_, renameErr = RenameProfile(context.Background(), configDir, "old", "new", false)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(renameErr, configlock.ErrLocked) {
		t.Fatalf("rename error = %v, want ErrLocked while an exporter holds the textfile", renameErr)
	}
}
