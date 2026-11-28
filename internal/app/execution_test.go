package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	managedaction "resticctl/internal/action"
	"resticctl/internal/profile"
	"resticctl/internal/restic"
	"resticctl/internal/runstatus"
	"resticctl/internal/schedule"
)

func TestConfiguredBackupDryRunIsNotRecorded(t *testing.T) {
	for _, test := range []struct {
		name    string
		args    []string
		command bool
	}{
		{"long", []string{"--dry-run"}, false},
		{"short", []string{"-n"}, false},
		{"explicit true", []string{"--dry-run=true"}, false},
		{"command arguments", []string{"-n=true"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			source := t.TempDir()
			backupProfile := profile.Profile{Name: "example", BackupPaths: []string{source}}
			if test.command {
				backupProfile.Commands = map[string]profile.ResticCommand{"backup": {Args: test.args}}
			} else {
				backupProfile.BackupArgs = test.args
			}
			runner := &recordingRunner{}
			err := NewService(func() (Runner, error) { return runner, nil }, time.Now).RunBackup(context.Background(), directory, backupProfile, false, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runstatus.LoadAction(directory, "example", schedule.ActionBackup); !errors.Is(err, runstatus.ErrNotRecorded) {
				t.Fatalf("dry run status was recorded: %v", err)
			}
			if len(runner.runs) != 1 || !hasDryRunOption(runner.runs[0].arguments) {
				t.Fatalf("Restic arguments = %#v", runner.runs)
			}
		})
	}
}

func TestRawDryRunSpellingsAreNotRecorded(t *testing.T) {
	for _, argument := range []string{"--dry-run", "-n", "--dry-run=true", "-n=true", "--dry-run=1", "-n=t", "-qn", "-qvn=true"} {
		t.Run(argument, func(t *testing.T) {
			directory := t.TempDir()
			runner := &recordingRunner{}
			err := NewService(func() (Runner, error) { return runner, nil }, time.Now).RunRecordedRestic(context.Background(), directory, profile.Profile{Name: "example"}, "forget", []string{argument}, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runstatus.LoadAction(directory, "example", schedule.ActionForget); !errors.Is(err, runstatus.ErrNotRecorded) {
				t.Fatalf("dry run status was recorded: %v", err)
			}
		})
	}
}

func TestConfiguredDryRunForOtherActionsIsNotRecorded(t *testing.T) {
	tests := []struct {
		name, command string
		profile       profile.Profile
		run           func(context.Context, RunnerFactory, string, profile.Profile) error
	}{
		{
			name: "forget arguments", command: schedule.ActionForget,
			profile: profile.Profile{Name: "example", ForgetArgs: []string{"-n"}},
			run: func(ctx context.Context, factory RunnerFactory, directory string, configured profile.Profile) error {
				return NewService(factory, time.Now).RunForget(ctx, directory, configured, false, false)
			},
		},
		{
			name: "configured raw command", command: schedule.ActionCopy,
			profile: profile.Profile{Name: "example", Commands: map[string]profile.ResticCommand{
				"copy": {Args: []string{"--dry-run=true"}},
			}},
			run: func(ctx context.Context, factory RunnerFactory, directory string, configured profile.Profile) error {
				return NewService(factory, time.Now).RunRecordedRestic(ctx, directory, configured, schedule.ActionCopy, nil, io.Discard)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			runner := &recordingRunner{}
			factory := func() (Runner, error) { return runner, nil }
			if err := test.run(context.Background(), factory, directory, test.profile); err != nil {
				t.Fatal(err)
			}
			if _, err := runstatus.LoadAction(directory, "example", test.command); !errors.Is(err, runstatus.ErrNotRecorded) {
				t.Fatalf("configured dry run status was recorded: %v", err)
			}
		})
	}
}

type concurrentScheduleExecutor struct {
	mu      sync.Mutex
	crontab []byte
}

type warningCopyRunner struct {
	recordingRunner
	failure error
}

func (runner *warningCopyRunner) Copy(ctx context.Context, config restic.CopyConfig, arguments []string) error {
	if err := runner.recordingRunner.Copy(ctx, config, arguments); err != nil {
		return err
	}
	if config.Destination.Repository == "local:warning" {
		return &restic.ExitError{Code: 3}
	}
	if config.Destination.Repository == "local:failed" {
		return runner.failure
	}
	return nil
}

func TestCopyBatchReportsOneLifecycle(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		t.Run(fmt.Sprintf("scheduled=%t", scheduled), func(t *testing.T) {
			directory := t.TempDir()
			configured := profile.Profile{
				Name: "example", Monitoring: profile.Monitoring{WarningPolicy: "warning"},
				Copies: map[string]profile.CopyTarget{
					"first":  {Repository: "local:warning"},
					"second": {Repository: "local:healthy"},
				},
			}
			var events []capturedMonitoringEvent
			service := NewService(func() (Runner, error) { return &warningCopyRunner{}, nil }, time.Now)
			service.NewReporter = func(profile.Profile, io.Writer) Reporter { return capturingReporter{events: &events} }
			if scheduled {
				manager := schedule.NewManager(schedule.WithExecutor(&concurrentScheduleExecutor{}), schedule.WithPlatform("linux", 1000))
				if _, err := manager.InstallAction(context.Background(), directory, configured.Name, "copy", "@daily", schedule.BackendCron, filepath.Join(directory, "resticctl"), false, false); err != nil {
					t.Fatal(err)
				}
				if _, err := service.ScheduledRun(context.Background(), manager, directory, configured, "copy", io.Discard); err != nil {
					t.Fatal(err)
				}
			} else if err := service.RunAction(context.Background(), directory, configured, "copy", false, false, io.Discard); err != nil {
				t.Fatal(err)
			}
			if len(events) != 4 {
				t.Fatalf("got %d monitoring events, want one aggregate lifecycle (4 events): %+v", len(events), events)
			}
			for _, event := range events {
				if event.status.TargetType == "copy" {
					t.Fatalf("nested target emitted an aggregate notification: %+v", event)
				}
			}
			if events[0].phase != "send-before" || events[1].phase != "warning" || events[2].phase != "send-after" || events[3].phase != "send-finally" || events[3].status.State != "warning" {
				t.Fatalf("wrong aggregate lifecycle: %+v", events)
			}
			for _, name := range configured.CopyTargetNames() {
				status, err := runstatus.LoadCopyTarget(directory, configured.Name, name)
				if err != nil || status.Warning != (name == "first") {
					t.Fatalf("target %s status=%+v error=%v", name, status, err)
				}
			}
		})
	}
}

func TestCopyBatchFailureRecordsTargetsAndReleasesProfileLock(t *testing.T) {
	directory := t.TempDir()
	failure := errors.New("copy failed")
	runner := &warningCopyRunner{failure: failure}
	configured := profile.Profile{
		Name: "example", Monitoring: profile.Monitoring{WarningPolicy: "warning", HistoryLimit: 2},
		Copies: map[string]profile.CopyTarget{
			"first": {Repository: "local:warning"}, "second": {Repository: "local:failed"},
		},
	}
	var events []capturedMonitoringEvent
	service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
	service.NewReporter = func(profile.Profile, io.Writer) Reporter { return capturingReporter{events: &events} }
	if err := service.RunAction(context.Background(), directory, configured, "copy", false, false, io.Discard); !errors.Is(err, failure) {
		t.Fatalf("batch error=%v", err)
	}
	if len(events) != 4 || events[2].phase != "send-after-fail" || events[3].phase != "send-finally" || events[3].status.State != "failed" || !events[3].status.Warning {
		t.Fatalf("wrong aggregate failure lifecycle: %+v", events)
	}
	for _, name := range configured.CopyTargetNames() {
		history, err := runstatus.LoadCopyTargetHistory(directory, configured.Name, name)
		if err != nil || len(history) != 1 {
			t.Fatalf("target %s history=%+v error=%v", name, history, err)
		}
		want := "warning"
		if name == "second" {
			want = "failed"
		}
		if history[0].State != want {
			t.Fatalf("target %s state=%s, want %s", name, history[0].State, want)
		}
	}
	if err := runstatus.WithProfileLock(context.Background(), directory, configured.Name, func() error { return nil }); err != nil {
		t.Fatalf("batch leaked profile lock: %v", err)
	}
}

func TestRunActionRejectsUnsupportedOptions(t *testing.T) {
	for _, test := range []struct {
		action        string
		dryRun, prune bool
	}{{"check", true, false}, {"backup", false, true}, {"copy", false, true}, {"prune", false, true}} {
		t.Run(test.action, func(t *testing.T) {
			called := false
			service := NewService(func() (Runner, error) { called = true; return &recordingRunner{}, nil }, time.Now)
			if err := service.RunAction(context.Background(), t.TempDir(), profile.Profile{Name: "example"}, test.action, test.dryRun, test.prune, io.Discard); err == nil || called {
				t.Fatalf("unsupported options reached execution: called=%t error=%v", called, err)
			}
			if test.action == "check" {
				configured := profile.Profile{Name: "example", CheckArgs: []string{"--dry-run"}}
				if err := service.RunCheck(context.Background(), t.TempDir(), configured); err == nil || called {
					t.Fatalf("configured unsupported dry run reached execution: called=%t error=%v", called, err)
				}
			}
		})
	}
}

func TestScheduledCopyPreservesTargetWarningsAndHistoryLimit(t *testing.T) {
	for _, policy := range []string{"warning", "success"} {
		t.Run(policy, func(t *testing.T) {
			directory := t.TempDir()
			manager := schedule.NewManager(schedule.WithExecutor(&concurrentScheduleExecutor{}), schedule.WithPlatform("linux", 1000))
			if _, err := manager.InstallAction(context.Background(), directory, "home", schedule.ActionCopy, "@daily", schedule.BackendCron, filepath.Join(directory, "resticctl"), false, false); err != nil {
				t.Fatal(err)
			}
			value := profile.Profile{
				Name: "home", Repository: "local:source",
				Monitoring: profile.Monitoring{WarningPolicy: policy, HistoryLimit: 2},
				Copies: map[string]profile.CopyTarget{
					"a-warning": {Repository: "local:warning"},
					"b-healthy": {Repository: "local:healthy"},
				},
			}
			runner := &warningCopyRunner{}
			for range 3 {
				if _, err := NewService(func() (Runner, error) { return runner, nil }, time.Now).ScheduledRun(context.Background(), manager, directory, value, schedule.ActionCopy, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			for _, target := range []string{"a-warning", "b-healthy"} {
				history, err := runstatus.LoadCopyTargetHistory(directory, value.Name, target)
				if err != nil {
					t.Fatal(err)
				}
				if len(history) != 2 {
					t.Fatalf("%s history length=%d, want 2", target, len(history))
				}
				status := history[0]
				warning := target == "a-warning"
				code, state := 0, "succeeded"
				if warning {
					code = 3
					if policy == "warning" {
						state = "warning"
					}
				}
				if status.Warning != warning || status.State != state || status.ExitCode == nil || *status.ExitCode != code {
					t.Fatalf("%s status=%+v", target, status)
				}
			}
			aggregate, err := runstatus.LoadAction(directory, value.Name, schedule.ActionCopy)
			if err != nil {
				t.Fatal(err)
			}
			if !aggregate.Warning || aggregate.ExitCode == nil || *aggregate.ExitCode != 3 {
				t.Fatalf("aggregate warning was lost: %+v", aggregate)
			}
		})
	}
}

func (executor *concurrentScheduleExecutor) Run(_ context.Context, input []byte, name string, arguments ...string) ([]byte, error) {
	executor.mu.Lock()
	defer executor.mu.Unlock()
	if name == "crontab" && slices.Equal(arguments, []string{"-l"}) {
		return append([]byte(nil), executor.crontab...), nil
	}
	if name == "crontab" && slices.Equal(arguments, []string{"-"}) {
		executor.crontab = append([]byte(nil), input...)
	}
	return nil, nil
}

type blockingBackupRunner struct {
	mu      sync.Mutex
	runs    int
	started chan struct{}
	release chan struct{}
}

func (runner *blockingBackupRunner) Run(_ context.Context, _ restic.Config, _ []string, _ string) error {
	runner.mu.Lock()
	runner.runs++
	current := runner.runs
	runner.mu.Unlock()
	if current == 1 {
		close(runner.started)
		<-runner.release
	}
	return nil
}

func (runner *blockingBackupRunner) RunHook(context.Context, []string) error { return nil }
func (runner *blockingBackupRunner) RunDatabase(context.Context, []string, map[string]string, string) error {
	return nil
}

func TestScheduledCatchUpRechecksDueStateAfterWaitingForLock(t *testing.T) {
	directory := t.TempDir()
	source := t.TempDir()
	installedAt := time.Date(2026, 9, 4, 8, 0, 0, 0, time.UTC)
	runAt := installedAt.Add(2 * time.Minute)
	executor := &concurrentScheduleExecutor{}
	manager := schedule.NewManager(
		schedule.WithExecutor(executor), schedule.WithPlatform("linux", 1000),
		schedule.WithClock(func() time.Time { return installedAt }),
	)
	_, err := manager.InstallSpec(context.Background(), schedule.Spec{
		Name: "example", Action: schedule.ActionBackup, Backend: schedule.BackendCron,
		Executable: filepath.Join(directory, "resticctl"), ConfigDir: directory,
		Expressions: []string{"* * * * *"}, CatchUp: true,
		LockMode: schedule.LockWait, LockWait: "2s", Permission: schedule.PermissionUser,
		Enabled: true, Start: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := &blockingBackupRunner{started: make(chan struct{}), release: make(chan struct{})}
	factory := func() (Runner, error) { return runner, nil }
	backupProfile := profile.Profile{Name: "example", BackupPaths: []string{source}}
	results := make(chan struct {
		due bool
		err error
	}, 2)
	for range 2 {
		go func() {
			due, runErr := NewService(factory, func() time.Time { return runAt }).ScheduledRun(context.Background(), manager, directory, backupProfile, schedule.ActionBackup, io.Discard)
			results <- struct {
				due bool
				err error
			}{due, runErr}
		}()
	}
	select {
	case <-runner.started:
	case <-time.After(time.Second):
		t.Fatal("first backup did not start")
	}
	close(runner.release)
	dueCount := 0
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.due {
			dueCount++
		}
	}
	if runner.runs != 1 || dueCount != 1 {
		t.Fatalf("backup runs=%d due results=%d, want 1 each", runner.runs, dueCount)
	}
	status, err := runstatus.LoadAction(directory, "example", schedule.ActionBackup)
	if err != nil {
		t.Fatal(err)
	}
	if !status.StartedAt.Equal(runAt) || status.DurationMS != 0 {
		t.Fatalf("recorded timing = %#v", status)
	}
}

func TestRawDryRunOverridesAreRecordedAccordingToEffectiveArguments(t *testing.T) {
	for _, test := range []struct {
		name                  string
		configured, arguments []string
		recorded              bool
	}{
		{"command override", []string{"--dry-run"}, []string{"--dry-run=false"}, true},
		{"raw override", nil, []string{"--dry-run", "-n=false"}, true},
		{"enable raw", []string{"--dry-run=false"}, []string{"-n"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			backupProfile := profile.Profile{Name: "example", Commands: map[string]profile.ResticCommand{"forget": {Args: test.configured}}}
			factory := func() (Runner, error) { return &recordingRunner{}, nil }
			if err := NewService(factory, time.Now).RunRecordedRestic(context.Background(), directory, backupProfile, "forget", test.arguments, io.Discard); err != nil {
				t.Fatal(err)
			}
			_, err := runstatus.LoadAction(directory, "example", "forget")
			if test.recorded && err != nil {
				t.Fatal(err)
			}
			if !test.recorded && !errors.Is(err, runstatus.ErrNotRecorded) {
				t.Fatalf("dry run was recorded: %v", err)
			}
		})
	}
}

func TestGlobalDryRunIsNotRecorded(t *testing.T) {
	directory := t.TempDir()
	backupProfile := profile.Profile{Name: "example", ResticArgs: []string{"--dry-run"}, BackupPaths: []string{t.TempDir()}}
	factory := func() (Runner, error) { return &recordingRunner{}, nil }
	if err := NewService(factory, time.Now).RunBackup(context.Background(), directory, backupProfile, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := runstatus.Load(directory, "example"); !errors.Is(err, runstatus.ErrNotRecorded) {
		t.Fatalf("dry run was recorded: %v", err)
	}
}

type remotePolicyRecorder struct{ remote bool }

func (policy *remotePolicyRecorder) Run(ctx context.Context, _ profile.Runtime, _, remote bool, run func(context.Context) error) error {
	policy.remote = remote
	return run(ctx)
}

func TestScheduledCopyChecksRemoteDestinations(t *testing.T) {
	directory := t.TempDir()
	executor := &concurrentScheduleExecutor{}
	manager := schedule.NewManager(schedule.WithExecutor(executor), schedule.WithPlatform("linux", 1000))
	if _, err := manager.InstallAction(context.Background(), directory, "example", "copy", "0 0 * * *", "cron", filepath.Join(directory, "resticctl"), false, false); err != nil {
		t.Fatal(err)
	}
	policy := &remotePolicyRecorder{}
	backupProfile := profile.Profile{Name: "example", Repository: "/local/source", Copies: map[string]profile.CopyTarget{"remote": {Repository: "s3:bucket"}}}
	factory := func() (Runner, error) { return &recordingRunner{}, nil }
	service := NewService(factory, time.Now)
	service.Policy = policy
	if _, err := service.ScheduledRun(context.Background(), manager, directory, backupProfile, "copy", io.Discard); err != nil {
		t.Fatal(err)
	}
	if !policy.remote {
		t.Fatal("remote copy destination bypassed network policy")
	}
}

type scheduledPolicyRecorder struct{ scheduled bool }

func (policy *scheduledPolicyRecorder) Run(ctx context.Context, _ profile.Runtime, scheduled, _ bool, run func(context.Context) error) error {
	policy.scheduled = scheduled
	if scheduled {
		return errors.New("scheduled job requires AC power")
	}
	return run(ctx)
}

func TestMemberWorkflowsPreserveScheduledPolicy(t *testing.T) {
	policy := &scheduledPolicyRecorder{}
	p := profile.Profile{Name: "example", Runtime: profile.Runtime{RequireACPower: true}, BackupPaths: []string{t.TempDir()}, ForgetArgs: []string{"--keep-last", "1"}, Copies: map[string]profile.CopyTarget{"target": {Repository: "local:target"}}}
	for _, action := range []string{"backup", "forget", "check", "prune", "copy"} {
		t.Run(action, func(t *testing.T) {
			directory := t.TempDir()
			runner := &recordingRunner{}
			factory := func() (Runner, error) { return runner, nil }
			service := NewService(factory, time.Now)
			service.Policy = policy
			ctx := WithScheduledExecution(context.Background())
			var err error
			switch action {
			case "backup":
				err = service.RunBackup(ctx, directory, p, false, io.Discard)
			case "forget":
				err = service.RunForget(ctx, directory, p, false, false)
			case "check":
				err = service.RunCheck(ctx, directory, p)
			case "prune":
				err = service.RunRecordedRestic(ctx, directory, p, action, nil, io.Discard)
			case "copy":
				err = service.RunCopy(ctx, directory, p, "target", false, io.Discard)
			}
			if err == nil || !policy.scheduled {
				t.Fatalf("scheduled policy ignored: %v", err)
			}
			if len(runner.runs) != 0 {
				t.Fatal("blocked scheduled workflow invoked Restic")
			}
		})
	}
}

func TestManagedActionCatalogHasExecutableWorkflows(t *testing.T) {
	for _, action := range managedaction.All() {
		t.Run(string(action), func(t *testing.T) {
			t.Parallel()
			directory := t.TempDir()
			runner := &recordingRunner{}
			service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
			configured := profile.Profile{Name: "example", BackupPaths: []string{t.TempDir()}, ForgetArgs: []string{"--keep-last", "1"}, Copies: map[string]profile.CopyTarget{"offsite": {Repository: "local:destination"}}}
			if err := service.RunAction(context.Background(), directory, configured, string(action), false, false, io.Discard); err != nil {
				t.Fatal(err)
			}
			if len(runner.runs) != 1 || runner.runs[0].arguments[0] != string(action) {
				t.Fatalf("action=%s runs=%v", action, runner.runs)
			}
			status, err := runstatus.LoadAction(directory, configured.Name, string(action))
			if err != nil || status.State != "succeeded" {
				t.Fatalf("status=%+v error=%v", status, err)
			}
		})
	}
}

func TestRecordedResticRejectsReservedArgumentBeforeRecording(t *testing.T) {
	directory := t.TempDir()
	runner := &recordingRunner{}
	var events []capturedMonitoringEvent
	service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
	service.NewReporter = func(profile.Profile, io.Writer) Reporter { return capturingReporter{events: &events} }
	configured := profile.Profile{Name: "example", Repository: "local:repo"}
	err := service.RunRecordedRestic(context.Background(), directory, configured, "check", []string{"--repo", "/elsewhere"}, io.Discard)
	if err == nil || len(runner.runs) != 0 {
		t.Fatalf("err=%v runs=%d", err, len(runner.runs))
	}
	if status, loadErr := runstatus.LoadAction(directory, "example", "check"); !errors.Is(loadErr, runstatus.ErrNotRecorded) {
		t.Fatalf("rejected arguments were recorded as a run: status=%+v err=%v", status, loadErr)
	}
	if len(events) != 0 {
		t.Fatalf("rejected arguments sent monitoring events: %+v", events)
	}
}

func TestRecordedResticRejectsReservedArgumentBeforeLockRecovery(t *testing.T) {
	runner := &recoveryClockRunner{}
	service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
	configured := profile.Profile{Name: "example", Repository: "local:repo",
		Runtime: profile.Runtime{RepositoryLockRecovery: &profile.RepositoryRecovery{Enabled: true, MinAge: "1h"}}}
	if err := service.RunRecordedRestic(context.Background(), t.TempDir(), configured, "check", []string{"--password-file", "/x"}, io.Discard); err == nil {
		t.Fatal("expected reserved argument rejection")
	}
	if !runner.recoveredAt.IsZero() {
		t.Fatal("repository lock recovery ran for rejected arguments")
	}
}

type failingDestinationRunner struct {
	recordingRunner
	failing   string
	attempted []string
}

func (runner *failingDestinationRunner) Copy(_ context.Context, config restic.CopyConfig, _ []string) error {
	runner.attempted = append(runner.attempted, config.Destination.Repository)
	if config.Destination.Repository == runner.failing {
		return errors.New("destination unreachable")
	}
	return nil
}

func TestCopyBatchAttemptsEveryTargetAfterFailure(t *testing.T) {
	directory := t.TempDir()
	runner := &failingDestinationRunner{failing: "local:a"}
	service := NewService(func() (Runner, error) { return runner, nil }, time.Now)
	configured := profile.Profile{Name: "example", Repository: "local:source",
		Copies: map[string]profile.CopyTarget{"a": {Repository: "local:a"}, "b": {Repository: "local:b"}}}
	if err := service.RunAction(context.Background(), directory, configured, "copy", false, false, io.Discard); err == nil {
		t.Fatal("expected batch failure")
	}
	if !slices.Equal(runner.attempted, []string{"local:a", "local:b"}) {
		t.Fatalf("attempted = %q", runner.attempted)
	}
	status, err := runstatus.LoadCopyTarget(directory, "example", "b")
	if err != nil || status.State != "succeeded" {
		t.Fatalf("target b status=%+v err=%v", status, err)
	}
}
