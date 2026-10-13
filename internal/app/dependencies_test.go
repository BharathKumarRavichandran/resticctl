package app

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"resticctl/internal/profile"
	"resticctl/internal/restic"
	"resticctl/internal/runstatus"
)

func TestServiceDependenciesAreIsolated(t *testing.T) {
	for i, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			directory := t.TempDir()
			clock := time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC)
			policy := &remotePolicyRecorder{}
			var events []capturedMonitoringEvent
			service := NewService(func() (Runner, error) { return &groupWarningRunner{}, nil }, func() time.Time { return clock })
			service.Policy = policy
			service.NewReporter = func(profile.Profile, io.Writer) Reporter { return capturingReporter{events: &events} }
			if err := service.RunCheck(context.Background(), directory, profile.Profile{Name: "example", Repository: "s3:test"}); err != nil {
				t.Fatal(err)
			}
			status, err := runstatus.LoadAction(directory, "example", "check")
			if err != nil || !status.StartedAt.Equal(clock) || !policy.remote || len(events) != 3 {
				t.Fatalf("status=%+v events=%v error=%v", status, events, err)
			}
		})
	}
}

type recoveryClockRunner struct {
	recordingRunner
	recoveredAt    time.Time
	recoveryDryRun bool
}

func (runner *recoveryClockRunner) RecoverRepositoryLocks(_ context.Context, _ restic.Config, _ time.Duration, dryRun bool, now time.Time) error {
	runner.recoveredAt = now
	runner.recoveryDryRun = dryRun
	return nil
}

func TestRepositoryRecoveryRespectsProfileLockAndDryRun(t *testing.T) {
	for _, action := range []string{"backup", "forget", "check", "prune", "copy", "raw"} {
		t.Run(action, func(t *testing.T) {
			directory := t.TempDir()
			runner := &recoveryClockRunner{}
			service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
			configured := profile.Profile{
				Name: "example", BackupPaths: []string{t.TempDir()}, ForgetArgs: []string{"--keep-last", "1"},
				Runtime: profile.Runtime{RepositoryLockRecovery: &profile.RepositoryRecovery{Enabled: true, MinAge: "1h"}},
				Copies:  map[string]profile.CopyTarget{"offsite": {Repository: "local:destination"}},
			}
			run := func(dryRun bool) error {
				switch action {
				case "copy":
					return service.RunCopy(context.Background(), directory, configured, "offsite", dryRun, io.Discard)
				case "raw":
					var args []string
					if dryRun {
						args = []string{"--dry-run"}
					}
					return service.RunRecordedRestic(context.Background(), directory, configured, "prune", args, io.Discard)
				default:
					return service.RunAction(context.Background(), directory, configured, action, dryRun, false, io.Discard)
				}
			}
			if err := runstatus.WithProfileLock(context.Background(), directory, configured.Name, func() error {
				if err := run(false); !errors.Is(err, runstatus.ErrLocked) {
					t.Fatalf("locked run error=%v", err)
				}
				if !runner.recoveredAt.IsZero() {
					t.Fatal("repository recovery ran while another action held the profile lock")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if action == "check" {
				return
			}
			if err := run(true); err != nil {
				t.Fatal(err)
			}
			if runner.recoveredAt.IsZero() || !runner.recoveryDryRun {
				t.Fatal("action dry run allowed mutating repository recovery")
			}
		})
	}
}

func TestRepositoryRecoveryUsesServiceClock(t *testing.T) {
	clock := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	runner := &recoveryClockRunner{}
	service := NewService(func() (Runner, error) { return runner, nil }, func() time.Time { return clock })
	configured := profile.Profile{Name: "example", Runtime: profile.Runtime{RepositoryLockRecovery: &profile.RepositoryRecovery{Enabled: true, MinAge: "1h"}}}
	if err := service.RunCheck(context.Background(), t.TempDir(), configured); err != nil {
		t.Fatal(err)
	}
	if !runner.recoveredAt.Equal(clock) {
		t.Fatalf("recovery clock=%s, want %s", runner.recoveredAt, clock)
	}
}

func TestBackupRejectsMissingCapabilitiesBeforeHooks(t *testing.T) {
	for _, configured := range []profile.Profile{
		{Stream: &profile.Stream{Filename: "data"}},
		{Monitoring: profile.Monitoring{BackupStatistics: true}},
		{InitializeRepository: true},
	} {
		runner := &hookRecordingRunner{}
		configured.RunBefore = []profile.Hook{{Command: []string{"before"}}}
		configured.RunFinally = []profile.Hook{{Command: []string{"finally"}}}
		if err := Backup(context.Background(), runner, configured, false, io.Discard); err == nil || len(runner.events) != 0 {
			t.Fatalf("invalid capabilities started workflow: events=%v error=%v", runner.events, err)
		}
	}
}

// A copy workflow needs no database execution or ordinary Restic Run method.
type copyOnlyRunner struct{ copied bool }

func (*copyOnlyRunner) RunHook(context.Context, []string) error { return nil }
func (runner *copyOnlyRunner) Copy(context.Context, restic.CopyConfig, []string) error {
	runner.copied = true
	return nil
}
func (*copyOnlyRunner) InitCopyDestination(context.Context, restic.CopyConfig, bool) error {
	return nil
}

func TestCopyRequiresOnlyCopyOperations(t *testing.T) {
	runner := &copyOnlyRunner{}
	configured := profile.Profile{Name: "example", Copies: map[string]profile.CopyTarget{"offsite": {Repository: "local:destination"}}}
	if err := Copy(context.Background(), runner, configured, "offsite", false); err != nil || !runner.copied {
		t.Fatalf("copied=%t error=%v", runner.copied, err)
	}
}

func TestRunCopyRejectsMissingCapabilitiesBeforeRecoveryAndRecording(t *testing.T) {
	runner := &recoveryClockRunner{}
	service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
	configured := profile.Profile{Name: "example", Copies: map[string]profile.CopyTarget{"offsite": {Repository: "local:destination", InitializeRepository: true}}, Runtime: profile.Runtime{RepositoryLockRecovery: &profile.RepositoryRecovery{Enabled: true, MinAge: "1h"}}}
	directory := t.TempDir()
	if err := service.RunCopy(context.Background(), directory, configured, "offsite", false, io.Discard); err == nil {
		t.Fatal("missing repository probing capability was accepted")
	}
	if !runner.recoveredAt.IsZero() || len(runner.runs) != 0 {
		t.Fatal("capability failure changed the repository")
	}
	if _, err := runstatus.LoadCopyTarget(directory, "example", "offsite"); !errors.Is(err, runstatus.ErrNotRecorded) {
		t.Fatal("capability failure was recorded as an action")
	}
}
