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
