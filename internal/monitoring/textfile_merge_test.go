package monitoring

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"resticctl/internal/runstatus"
)

func TestTargetCopyExportKeepsAggregateCopyMetric(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.prom")
	aggregate := runstatus.Status{Profile: "example", Action: "copy", Command: "copy", State: "succeeded"}
	target := runstatus.Status{Profile: "example", Action: "copy", Command: "copy", TargetType: "copy", TargetName: "offsite", State: "failed"}
	for _, status := range []runstatus.Status{aggregate, target} {
		if err := writePrometheus(context.Background(), path, status); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "resticctl_run_success{" + metricLabels(aggregate) + "} 1\n"
	if !strings.Contains(string(data), want) {
		t.Fatalf("aggregate copy metric %q was deleted by a target copy export:\n%s", want, data)
	}
}

func TestFailedRunKeepsLastSuccessTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.prom")
	lastSuccess := time.Unix(1700000000, 0)
	finished := lastSuccess.Add(24 * time.Hour)
	status := runstatus.Status{Profile: "example", Action: "backup", Command: "backup", State: "failed", FinishedAt: &finished, LastSuccessAt: &lastSuccess}
	if err := writePrometheus(context.Background(), path, status); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "resticctl_run_last_success_timestamp_seconds{" + metricLabels(status) + "} 1700000000\n"
	if !strings.Contains(string(data), want) {
		t.Fatalf("textfile lacks %q:\n%s", want, data)
	}
}
