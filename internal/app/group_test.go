package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"resticctl/internal/group"
	"resticctl/internal/profile"
	"resticctl/internal/restic"
	"resticctl/internal/runstatus"
	"resticctl/internal/schedule"
	"resticctl/internal/securefile"
)

func createWorkflowGroup(t *testing.T, policy string) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.MkdirAll(profile.Dir(directory), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"warning", "healthy"} {
		document := map[string]any{
			"repository":  "local:" + name,
			"credentials": map[string]any{"password": map[string]string{"value": "test"}},
			"monitoring":  map[string]any{"warning_policy": policy, "history_limit": 2, "status_file": "", "prometheus_textfile": "", "logs": []any{}},
		}
		data, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		if err := securefile.WriteAtomic(filepath.Join(profile.Dir(directory), name+".json"), data); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := group.Create(directory, group.Group{Name: "daily", Profiles: []string{"warning", "healthy"}, ContinueOnError: true}); err != nil {
		t.Fatal(err)
	}
	return directory
}

type groupWarningRunner struct{ runs int }

func (runner *groupWarningRunner) Run(_ context.Context, config restic.Config, _ []string, _ string) error {
	runner.runs++
	if config.Repository == "local:warning" {
		return &restic.ExitError{Code: 3}
	}
	return nil
}

func TestGroupsPreserveMemberWarnings(t *testing.T) {
	for _, policy := range []string{"warning", "success", "failure"} {
		for _, scheduled := range []bool{false, true} {
			name := policy + "/manual"
			if scheduled {
				name = policy + "/scheduled"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				directory := createWorkflowGroup(t, policy)
				runner := &groupWarningRunner{}
				service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
				var err error
				if scheduled {
					manager := schedule.NewManager(schedule.WithExecutor(&concurrentScheduleExecutor{}), schedule.WithPlatform("linux", 1000))
					_, err = manager.InstallSpec(context.Background(), schedule.Spec{Name: "daily", TargetType: schedule.TargetGroup, Action: "check", Expressions: []string{"@daily"}, Backend: "cron", Executable: filepath.Join(directory, "resticctl"), ConfigDir: directory, Enabled: true, Start: true})
					if err != nil {
						t.Fatal(err)
					}
					var due bool
					due, err = service.ScheduledGroup(context.Background(), manager, directory, "daily", "check", io.Discard)
					if !due {
						t.Fatalf("scheduled group did not run: %v", err)
					}
				} else {
					err = service.RunGroup(context.Background(), directory, "daily", "check", false, false, io.Discard, nil)
				}
				if (err != nil) != (policy == "failure") {
					t.Fatalf("run error=%v", err)
				}
				status, err := runstatus.LoadGroupAction(directory, "daily", "check")
				if err != nil {
					t.Fatal(err)
				}
				want := "succeeded"
				if policy == "warning" {
					want = "warning"
				} else if policy == "failure" {
					want = "failed"
				}
				if status.State != want || !status.Warning || status.ExitCode == nil || *status.ExitCode != 3 || runner.runs != 2 {
					t.Fatalf("status=%+v runs=%d", status, runner.runs)
				}
			})
		}
	}
}

type failingGroupRunner struct {
	err  error
	runs int
}

func (runner *failingGroupRunner) Run(context.Context, restic.Config, []string, string) error {
	runner.runs++
	return runner.err
}

func TestGroupProgressFailurePreservesExecutionErrorAndReleasesLock(t *testing.T) {
	directory := createWorkflowGroup(t, "failure")
	runErr, progressErr := errors.New("execution failed"), errors.New("progress failed")
	service := NewService(func() (Runner, error) { return &failingGroupRunner{err: runErr}, nil }, time.Now)
	err := service.RunGroup(context.Background(), directory, "daily", "check", false, false, io.Discard, func(event GroupProgress) error {
		if event.Phase == "failed" {
			return progressErr
		}
		return nil
	})
	if !errors.Is(err, runErr) || !errors.Is(err, progressErr) {
		t.Fatalf("error=%v", err)
	}
	status, err := runstatus.LoadGroupAction(directory, "daily", "check")
	if err != nil || status.State != "failed" {
		t.Fatalf("status=%+v error=%v", status, err)
	}
	recorder, err := runstatus.BeginGroupAction(directory, "daily", "check", time.Now())
	if err != nil {
		t.Fatalf("group lock leaked: %v", err)
	}
	if err := recorder.Finish(nil, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestGroupCancellationStopsEvenWithContinueOnError(t *testing.T) {
	directory := createWorkflowGroup(t, "failure")
	runner := &failingGroupRunner{err: context.Canceled}
	service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
	err := service.RunGroup(context.Background(), directory, "daily", "check", false, false, io.Discard, nil)
	if !errors.Is(err, context.Canceled) || runner.runs != 1 {
		t.Fatalf("error=%v runs=%d", err, runner.runs)
	}
	status, err := runstatus.LoadGroupAction(directory, "daily", "check")
	if err != nil || status.State != "cancelled" {
		t.Fatalf("status=%+v error=%v", status, err)
	}
}

func TestGroupRejectsUnsupportedOptionsBeforeExecutingMembers(t *testing.T) {
	for _, test := range []struct {
		action        string
		dryRun, prune bool
	}{{"check", true, false}, {"check", false, true}} {
		t.Run(fmt.Sprintf("dryRun=%t/prune=%t", test.dryRun, test.prune), func(t *testing.T) {
			directory := createWorkflowGroup(t, "failure")
			runner := &groupWarningRunner{}
			service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
			if err := service.RunGroup(context.Background(), directory, "daily", test.action, test.dryRun, test.prune, io.Discard, nil); err == nil || runner.runs != 0 {
				t.Fatalf("unsupported options executed group: runs=%d error=%v", runner.runs, err)
			}
			if _, err := runstatus.LoadGroupAction(directory, "daily", test.action); !errors.Is(err, runstatus.ErrNotRecorded) {
				t.Fatalf("unsupported options recorded group: %v", err)
			}
		})
	}
}
