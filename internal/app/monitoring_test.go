package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"resticctl/internal/profile"
	"resticctl/internal/restic"
	"resticctl/internal/runstatus"
	"resticctl/internal/securefile"
)

type statusSabotageRunner struct {
	recordingRunner
	statusDirectory string
}

func (runner *statusSabotageRunner) Run(context.Context, restic.Config, []string, string) error {
	if err := os.Remove(runner.statusDirectory); err != nil {
		return err
	}
	return os.Mkdir(runner.statusDirectory, 0o700)
}

type capturedMonitoringEvent struct {
	phase  string
	status runstatus.Status
}

type capturingReporter struct {
	events *[]capturedMonitoringEvent
}

func (reporter capturingReporter) Report(_ context.Context, phase string, status runstatus.Status) error {
	*reporter.events = append(*reporter.events, capturedMonitoringEvent{phase: phase, status: status})
	return nil
}

type warningRunner struct{ recordingRunner }

func (runner *warningRunner) Run(context.Context, restic.Config, []string, string) error {
	return &restic.ExitError{Code: 3}
}

func TestInvokeResticWarningPolicy(t *testing.T) {
	for _, test := range []struct {
		policy                      string
		wantError, wantWarningState bool
	}{{"failure", true, false}, {"warning", false, true}, {"success", false, false}} {
		t.Run(test.policy, func(t *testing.T) {
			ctx, observation := observe(context.Background())
			err := invokeRestic(ctx, &warningRunner{}, profile.Profile{Monitoring: profile.Monitoring{WarningPolicy: test.policy}}, []string{"check"}, "")
			if (err != nil) != test.wantError {
				t.Fatalf("error = %v", err)
			}
			outcome := observation.outcome(err, 1)
			if !outcome.Warning || outcome.WarningState != test.wantWarningState || outcome.ExitCode == nil || *outcome.ExitCode != 3 {
				t.Fatalf("outcome = %#v", outcome)
			}
		})
	}
}

func TestInsertOptionBeforePathSeparator(t *testing.T) {
	arguments := insertOption([]string{"backup", "--", "files"}, "--json")
	if got := strings.Join(arguments, " "); got != "backup --json -- files" {
		t.Fatalf("arguments = %s", got)
	}
}

func TestMonitoringFailureDoesNotMaskSuccessfulAction(t *testing.T) {
	directory := t.TempDir()
	blockedParent := filepath.Join(directory, "not-a-directory")
	if err := os.WriteFile(blockedParent, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	backupProfile := profile.Profile{Name: "example", Monitoring: profile.Monitoring{HistoryLimit: 1, WarningPolicy: "failure", StatusFile: filepath.Join(blockedParent, "status.json")}}
	err := NewService(func() (Runner, error) { return &recordingRunner{}, nil }, time.Now).RunCheck(context.Background(), directory, backupProfile)
	if err != nil {
		t.Fatalf("RunCheck error = %v", err)
	}
}

func TestStatusFinalizationFailureReportsControllerFailure(t *testing.T) {
	var events []capturedMonitoringEvent
	directory := t.TempDir()
	runner := &statusSabotageRunner{statusDirectory: filepath.Join(directory, "status", "profiles", "example", "check.json")}
	backupProfile := profile.Profile{Name: "example", Monitoring: profile.Monitoring{HistoryLimit: 1}}
	service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
	service.NewReporter = func(profile.Profile, io.Writer) Reporter { return capturingReporter{events: &events} }
	err := service.RunCheck(context.Background(), directory, backupProfile)
	if err == nil {
		t.Fatal("RunCheck succeeded despite status finalization failure")
	}
	if len(events) != 3 || events[0].phase != "send-before" || events[1].phase != "send-after-fail" || events[2].phase != "send-finally" {
		t.Fatalf("monitoring phases = %#v", events)
	}
	for _, event := range events[1:] {
		if event.status.State != "failed" || event.status.ErrorCategory != "controller" {
			t.Fatalf("monitoring event = %#v", event)
		}
	}
}

func TestResticWarningPolicyDoesNotSuppressCleanupOrCancellation(t *testing.T) {
	for _, policy := range []string{"warning", "success"} {
		t.Run(policy, func(t *testing.T) {
			ctx, observation := observe(context.Background())
			cleanupErr := errors.New("password file cleanup failed")
			failure := fmt.Errorf("wrapped run failure: %w", errors.Join(&restic.ExitError{Code: 3}, cleanupErr, context.Canceled))
			err := applyResticExitPolicy(ctx, profile.Profile{Monitoring: profile.Monitoring{WarningPolicy: policy}}, failure)
			if !errors.Is(err, cleanupErr) || !errors.Is(err, context.Canceled) {
				t.Fatalf("warning policy suppressed a controller failure: %v", err)
			}
			outcome := observation.outcome(err, 1)
			if !outcome.Warning || outcome.ExitCode == nil || *outcome.ExitCode != 3 || outcome.Err == nil {
				t.Fatalf("warning or failure state lost: %#v", outcome)
			}
		})
	}
}

func TestDefaultMonitoringWritesSuccessfulAndFailedActions(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed=%t", failed), func(t *testing.T) {
			configDir := t.TempDir()
			directory := profile.Dir(configDir)
			if err := os.MkdirAll(directory, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := securefile.WriteAtomic(filepath.Join(directory, "example.json"), []byte(`{"repository":"repo","credentials":{"password":{"value":"test"}}}`)); err != nil {
				t.Fatal(err)
			}
			loaded, err := profile.Load(directory, "example")
			if err != nil {
				t.Fatal(err)
			}
			var runner Runner = &recordingRunner{}
			if failed {
				runner = &warningRunner{}
			}
			err = NewService(func() (Runner, error) { return runner, nil }, time.Now).RunCheck(context.Background(), configDir, loaded)
			if (err != nil) != failed {
				t.Fatalf("error=%v", err)
			}
			root := filepath.Join(configDir, "monitoring", "example")
			statusData, err := os.ReadFile(loaded.Monitoring.StatusFile)
			if err != nil {
				t.Fatal(err)
			}
			var status runstatus.Status
			if err := json.Unmarshal(statusData, &status); err != nil {
				t.Fatal(err)
			}
			want := "succeeded"
			if failed {
				want = "failed"
			}
			if status.State != want || status.Command != "check" {
				t.Fatalf("status=%+v", status)
			}
			for _, name := range []string{"latest.json", "latest-check.json", "metrics.prom", "events.jsonl"} {
				data, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || len(data) == 0 {
					t.Fatalf("%s data=%s error=%v", name, data, err)
				}
			}
		})
	}
}

func TestDefaultMonitoringSkipsDryRun(t *testing.T) {
	configDir := t.TempDir()
	directory := profile.Dir(configDir)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := securefile.WriteAtomic(filepath.Join(directory, "example.json"), []byte(`{"repository":"repo","backup_paths":["."],"credentials":{"password":{"value":"test"}}}`)); err != nil {
		t.Fatal(err)
	}
	loaded, err := profile.Load(directory, "example")
	if err != nil {
		t.Fatal(err)
	}
	if err := NewService(func() (Runner, error) { return &recordingRunner{}, nil }, time.Now).RunBackup(context.Background(), configDir, loaded, true, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(configDir, "monitoring")); !os.IsNotExist(err) {
		t.Fatalf("dry run created monitoring output: %v", err)
	}
}

func (runner *warningRunner) RunWithResult(ctx context.Context, config restic.Config, arguments []string, cwd string) (restic.Result, error) {
	return restic.Result{}, runner.Run(ctx, config, arguments, cwd)
}

func (runner *statusSabotageRunner) RunWithResult(ctx context.Context, config restic.Config, arguments []string, cwd string) (restic.Result, error) {
	return restic.Result{}, runner.Run(ctx, config, arguments, cwd)
}
