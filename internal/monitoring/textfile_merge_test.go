package monitoring

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
