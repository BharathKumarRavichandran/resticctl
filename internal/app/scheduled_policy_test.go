package app

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"resticctl/internal/profile"
	"resticctl/internal/runstatus"
	"resticctl/internal/schedule"
)

type rejectingPolicy struct{}

func (rejectingPolicy) Run(context.Context, profile.Runtime, bool, bool, func(context.Context) error) error {
	return errors.New("scheduled job requires AC power")
}

func TestScheduledPolicyRejectionReportsRecordedFailure(t *testing.T) {
	directory := t.TempDir()
	manager := schedule.NewManager(schedule.WithExecutor(&concurrentScheduleExecutor{}), schedule.WithPlatform("linux", 1000))
	if _, err := manager.InstallAction(context.Background(), directory, "example", "check", "@daily", schedule.BackendCron, filepath.Join(directory, "resticctl"), false, false); err != nil {
		t.Fatal(err)
	}
	var events []capturedMonitoringEvent
	service := NewService(func() (Runner, error) { return &recordingRunner{}, nil }, time.Now)
	service.Policy = rejectingPolicy{}
	service.NewReporter = func(profile.Profile, io.Writer) Reporter { return capturingReporter{events: &events} }
	due, err := service.ScheduledRun(context.Background(), manager, directory, profile.Profile{Name: "example"}, "check", io.Discard)
	if !due || err == nil {
		t.Fatalf("due=%t err=%v", due, err)
	}
	status, loadErr := runstatus.LoadAction(directory, "example", "check")
	if loadErr != nil || status.State != "failed" {
		t.Fatalf("status=%+v err=%v", status, loadErr)
	}
	var finally bool
	for _, event := range events {
		finally = finally || (event.phase == "send-finally" && event.status.State == "failed")
	}
	if !finally {
		t.Fatalf("recorded status is failed but monitoring never received send-finally; events=%+v", events)
	}
}

func TestScheduledGroupRecordsMembersRejectedByHostPolicy(t *testing.T) {
	directory := createWorkflowGroup(t, "failure")
	manager := schedule.NewManager(schedule.WithExecutor(&concurrentScheduleExecutor{}), schedule.WithPlatform("linux", 1000))
	if _, err := manager.InstallSpec(context.Background(), schedule.Spec{Name: "daily", TargetType: schedule.TargetGroup, Action: "check", Expressions: []string{"@daily"}, Backend: "cron", Executable: filepath.Join(directory, "resticctl"), ConfigDir: directory, Enabled: true, Start: true}); err != nil {
		t.Fatal(err)
	}
	var events []capturedMonitoringEvent
	service := NewService(func() (Runner, error) { return &recordingRunner{}, nil }, time.Now)
	service.Policy = rejectingPolicy{}
	service.NewReporter = func(profile.Profile, io.Writer) Reporter { return capturingReporter{events: &events} }
	if due, err := service.ScheduledGroup(context.Background(), manager, directory, "daily", "check", io.Discard); !due || err == nil {
		t.Fatalf("due=%t err=%v", due, err)
	}
	for _, member := range []string{"warning", "healthy"} {
		status, err := runstatus.LoadAction(directory, member, "check")
		if err != nil || status.State != "failed" {
			t.Errorf("member %s status=%+v err=%v", member, status, err)
		}
	}
	finals := 0
	for _, event := range events {
		if event.phase == "send-finally" && event.status.State == "failed" {
			finals++
		}
	}
	if finals != 2 {
		t.Fatalf("failed send-finally events = %d, want 2; events=%+v", finals, events)
	}
}
