package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	managedaction "resticctl/internal/action"
	"resticctl/internal/target"
)

type execution struct {
	input     string
	name      string
	arguments []string
}

type fakeExecutor struct {
	windowsTasks    map[string][]byte
	systemdEnabled  map[string]bool
	systemdActive   map[string]bool
	executions      []execution
	crontab         string
	crontabError    error
	launchctlOutput []byte
	launchctlError  error
	callback        func(execution)
}

type executorFunc func(context.Context, []byte, string, ...string) ([]byte, error)

func (function executorFunc) Run(ctx context.Context, input []byte, name string, arguments ...string) ([]byte, error) {
	return function(ctx, input, name, arguments...)
}

func (executor *fakeExecutor) Run(_ context.Context, input []byte, name string, arguments ...string) ([]byte, error) {
	current := execution{input: string(input), name: name, arguments: append([]string(nil), arguments...)}
	executor.executions = append(executor.executions, current)
	if executor.callback != nil {
		executor.callback(current)
	}
	if name == "crontab" && slices.Equal(arguments, []string{"-l"}) {
		if executor.crontabError != nil {
			return []byte("permission denied"), executor.crontabError
		}
		return []byte(executor.crontab), nil
	}
	if name == "crontab" && slices.Equal(arguments, []string{"-"}) {
		executor.crontab = string(input)
	}
	if name == "schtasks" && len(arguments) > 0 {
		if arguments[0] == "/Create" {
			data, err := os.ReadFile(arguments[4])
			if err != nil {
				return nil, err
			}
			if executor.windowsTasks == nil {
				executor.windowsTasks = make(map[string][]byte)
			}
			executor.windowsTasks[arguments[2]] = data
		}
		if arguments[0] == "/Query" && len(arguments) == 4 && arguments[3] == "/XML" {
			data, ok := executor.windowsTasks[arguments[2]]
			if !ok {
				return nil, errors.New("task not found")
			}
			return data, nil
		}
		if arguments[0] == "/Delete" {
			delete(executor.windowsTasks, arguments[2])
		}
	}
	if name == "systemctl" && len(arguments) > 0 {
		if executor.systemdEnabled == nil {
			executor.systemdEnabled = make(map[string]bool)
			executor.systemdActive = make(map[string]bool)
		}
		verb := arguments[0]
		scope := "system:"
		if verb == "--user" {
			verb = arguments[1]
			scope = "user:"
		}
		key := scope + arguments[len(arguments)-1]
		switch verb {
		case "enable":
			executor.systemdEnabled[key] = true
		case "disable":
			executor.systemdEnabled[key] = false
			if slices.Contains(arguments, "--now") {
				executor.systemdActive[key] = false
			}
		case "start":
			executor.systemdActive[key] = true
		case "stop":
			executor.systemdActive[key] = false
		case "is-enabled":
			if executor.systemdEnabled[key] {
				return []byte("enabled\n"), nil
			}
			return []byte("disabled\n"), errors.New("exit 1")
		case "is-active":
			if executor.systemdActive[key] {
				return []byte("active\n"), nil
			}
			return []byte("inactive\n"), errors.New("exit 3")
		}
	}
	if name == "launchctl" && executor.launchctlError != nil {
		return executor.launchctlOutput, executor.launchctlError
	}
	return nil, nil
}

func TestCronInstallReplaceAndRemove(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{crontab: "MAILTO=user@example.com\n"}
	now := time.Date(2026, 8, 30, 1, 2, 3, 0, time.UTC)
	manager := Manager{executor: executor, goos: "linux", uid: 1000, now: func() time.Time { return now }}

	executable, err := filepath.Abs("/usr/local/bin/resticctl")
	if err != nil {
		t.Fatal(err)
	}
	state, err := manager.Install(context.Background(), directory, "example", "15 2 * * *", BackendAuto, executable, false)
	if err != nil {
		t.Fatal(err)
	}
	if state.Backend != BackendCron || state.Expression != "15 2 * * *" {
		t.Fatalf("state = %#v", state)
	}
	for _, expected := range []string{"MAILTO=user@example.com", "# resticctl:example:begin", "15 2 * * *", shellQuote(executable), "'--config-dir'", "'backup'", "'example'"} {
		if !strings.Contains(executor.crontab, expected) {
			t.Fatalf("crontab does not contain %q:\n%s", expected, executor.crontab)
		}
	}
	loaded, err := Load(directory, "example")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Installed != now {
		t.Fatalf("installed = %s, want %s", loaded.Installed, now)
	}

	if _, err := manager.Install(context.Background(), directory, "example", "30 3 * * *", BackendCron, executable, false); err != nil {
		t.Fatal(err)
	}
	if strings.Count(executor.crontab, "# resticctl:example:begin") != 1 || strings.Contains(executor.crontab, "15 2 * * *") {
		t.Fatalf("schedule was not replaced:\n%s", executor.crontab)
	}
	if err := manager.Remove(context.Background(), directory, "example"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(executor.crontab, "resticctl:example") {
		t.Fatalf("schedule was not removed:\n%s", executor.crontab)
	}
	if _, err := os.Stat(filepath.Join(directory, "schedules", "example.json")); !os.IsNotExist(err) {
		t.Fatalf("schedule state still exists: %v", err)
	}
}

func TestLaunchdInstallRendersPrivatePlist(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	launchAgents := filepath.Join(directory, "Library", "LaunchAgents")
	manager := Manager{executor: executor, goos: "darwin", uid: 501, launchAgentsDir: launchAgents, now: time.Now}
	executable, err := filepath.Abs("/Applications/Restic Tools/resticctl")
	if err != nil {
		t.Fatal(err)
	}
	state, err := manager.Install(context.Background(), directory, "mac", "5 1 * * *", BackendAuto, executable, true)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(state.JobFile)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, expected := range []string{"io.resticctl.backup.mac", "<key>Minute</key><integer>5</integer>", "<key>Hour</key><integer>1</integer>", xmlText(executable), "<string>schedule</string>", "<string>run</string>", "<string>mac</string>", "<key>RunAtLoad</key><true/>"} {
		if !strings.Contains(content, expected) {
			t.Fatalf("plist does not contain %q:\n%s", expected, content)
		}
	}
	info, err := os.Stat(state.JobFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("plist mode = %o, want 600", info.Mode().Perm())
	}
	if filepath.Dir(state.JobFile) != launchAgents {
		t.Fatalf("job file = %s, want directory %s", state.JobFile, launchAgents)
	}
	last := executor.executions[len(executor.executions)-1]
	if last.name != "launchctl" || !slices.Equal(last.arguments, []string{"bootstrap", "gui/501", state.JobFile}) {
		t.Fatalf("launchctl execution = %#v", last)
	}
	legacyPath := filepath.Join(directory, "schedules", launchdLabel("mac", ActionBackup)+".plist")
	if err := os.WriteFile(legacyPath, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Remove(context.Background(), directory, "mac"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{state.JobFile, legacyPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("launchd job still exists at %s: %v", path, err)
		}
	}
}

func TestInstallPublishesStateBeforeLaunchdActivation(t *testing.T) {
	directory := t.TempDir()
	var activationErr error
	activated := false
	executor := &fakeExecutor{}
	executor.callback = func(current execution) {
		if current.name != "launchctl" || !slices.Contains(current.arguments, "bootstrap") {
			return
		}
		activated = true
		_, activationErr = Load(directory, "example")
	}
	manager := Manager{
		executor: executor, goos: "darwin", uid: 501,
		launchAgentsDir: filepath.Join(directory, "Library", "LaunchAgents"), now: time.Now,
	}
	state, err := manager.Install(context.Background(), directory, "example", "5 1 * * *", BackendLaunchd, "/bin/resticctl", true)
	if err != nil {
		t.Fatal(err)
	}
	if !activated || activationErr != nil {
		t.Fatalf("activated=%t state load error=%v", activated, activationErr)
	}
	if state.DefinitionHash == "" {
		t.Fatal("final schedule state has no definition hash")
	}
}

func TestVerifyLaunchdScheduleDetectsMissingJob(t *testing.T) {
	directory := t.TempDir()
	manager := Manager{
		executor: &fakeExecutor{}, goos: "darwin", uid: 501,
		launchAgentsDir: filepath.Join(directory, "Library", "LaunchAgents"), now: time.Now,
	}
	state, err := manager.Install(context.Background(), directory, "mac", "5 1 * * *", BackendLaunchd, "/bin/resticctl", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Verify(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(state.JobFile); err != nil {
		t.Fatal(err)
	}
	if err := manager.Verify(context.Background(), state); !errors.Is(err, ErrDrift) {
		t.Fatalf("Verify error = %v, want drift", err)
	}
}

func TestBackupAndForgetSchedulesAreIndependent(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	manager := Manager{executor: executor, goos: "linux", uid: 1000, now: time.Now}
	if _, err := manager.Install(context.Background(), directory, "example", "0 2 * * *", BackendCron, "/bin/resticctl", false); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.InstallAction(context.Background(), directory, "example", ActionForget, "@daily", BackendCron, "/bin/resticctl", true, true); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"resticctl:example:begin", "resticctl:example:forget:begin"} {
		if !strings.Contains(executor.crontab, marker) {
			t.Fatalf("crontab does not contain %q:\n%s", marker, executor.crontab)
		}
	}
	forget, err := LoadAction(directory, "example", ActionForget)
	if err != nil {
		t.Fatal(err)
	}
	if forget.Expression != "0 0 * * *" || !forget.Prune || !forget.CatchUp {
		t.Fatalf("forget schedule = %#v", forget)
	}
	if err := manager.RemoveAction(context.Background(), directory, "example", ActionForget); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(executor.crontab, "resticctl:example:begin") || strings.Contains(executor.crontab, "resticctl:example:forget:begin") {
		t.Fatalf("removing forget affected backup schedule:\n%s", executor.crontab)
	}
}

func TestGroupScheduleHasDistinctIdentityAndInvocation(t *testing.T) {
	directory := t.TempDir()
	manager := NewManager(WithExecutor(&fakeExecutor{}), WithPlatform("linux", 1000), WithClock(time.Now))
	state, err := manager.InstallSpec(context.Background(), Spec{
		Name: "daily", TargetType: TargetGroup, Action: ActionCheck, Expressions: []string{"@daily"},
		Backend: BackendCron, Executable: "/bin/resticctl", ConfigDir: directory,
		Permission: PermissionUser, Enabled: true, Start: true, DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if state.Profile != "daily" || state.TargetType != TargetGroup || state.TargetName != "daily" {
		t.Fatalf("state = %#v", state)
	}
	profileState := state
	profileState.Profile = "group-daily"
	profileState.TargetType = TargetProfile
	profileState.TargetName = "group-daily"
	if targetIdentity(state) == targetIdentity(profileState) || nativeID(state) == nativeID(profileState) {
		t.Fatalf("group and profile identities collide: %q", targetIdentity(state))
	}
	for _, expected := range []string{"'schedule' 'run' 'daily'", "'--action' 'check'", "'--group'"} {
		if !strings.Contains(state.Rendered, expected) {
			t.Fatalf("rendered schedule does not contain %q:\n%s", expected, state.Rendered)
		}
	}
}

func TestListReturnsRecordedSchedulesInStableOrder(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	manager := Manager{executor: executor, goos: "linux", uid: 1000, now: time.Now}
	for _, item := range []struct{ name, action string }{{"zeta", ActionForget}, {"alpha", ActionCheck}, {"alpha", ActionBackup}} {
		if _, err := manager.InstallAction(context.Background(), directory, item.name, item.action, "0 2 * * *", BackendCron, "/bin/resticctl", false, false); err != nil {
			t.Fatal(err)
		}
	}
	states, err := List(directory, "")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(states))
	for i, state := range states {
		got[i] = state.Profile + "/" + state.Action
	}
	want := []string{"alpha/backup", "alpha/check", "zeta/forget"}
	if !slices.Equal(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
	states, err = List(directory, "alpha")
	if err != nil || len(states) != 2 {
		t.Fatalf("filtered List = %#v, %v", states, err)
	}
}

func TestLoadActionValidatesAllExpressionsAndLegacyActivationDefaults(t *testing.T) {
	directory := t.TempDir()
	manager := Manager{executor: &fakeExecutor{}, goos: "linux", uid: 1000, now: time.Now}
	state, err := manager.InstallSpec(context.Background(), Spec{
		Name: "example", Action: ActionBackup, Backend: BackendCron,
		Executable: "/bin/resticctl", ConfigDir: directory,
		Expressions: []string{"0 2 * * *", "0 14 * * *"},
		Permission:  PermissionUser, Enabled: true, Start: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := statePath(directory, target.ForProfile("example"), ActionBackup)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var encoded map[string]any
	if err := json.Unmarshal(data, &encoded); err != nil {
		t.Fatal(err)
	}
	delete(encoded, "enabled")
	delete(encoded, "start")
	data, err = json.Marshal(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(directory, "example")
	if err != nil || !loaded.Enabled || !loaded.Start {
		t.Fatalf("legacy state = %#v, error = %v", loaded, err)
	}

	encoded["expressions"] = []string{state.Expression, "invalid"}
	data, err = json.Marshal(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(directory, "example"); err == nil || !strings.Contains(err.Error(), "expression 2") {
		t.Fatalf("invalid secondary expression error = %v", err)
	}
}

func TestScheduleValidation(t *testing.T) {
	manager := Manager{executor: &fakeExecutor{}, goos: "linux", uid: 1000, now: time.Now}
	for _, expression := range []string{"", "0 1 * *", "0 1 * * *\n* * * * *", "0 1 $ * *"} {
		if _, err := manager.Install(context.Background(), t.TempDir(), "example", expression, BackendCron, "/bin/resticctl", false); err == nil {
			t.Fatalf("expression %q was accepted", expression)
		}
	}
}

func TestFailedInstallRemovesProvisionalState(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{crontabError: errors.New("crontab unavailable")}
	manager := Manager{executor: executor, goos: "linux", uid: 1000, now: time.Now}
	if _, err := manager.Install(context.Background(), directory, "example", "0 2 * * *", BackendCron, "/bin/resticctl", false); err == nil {
		t.Fatal("installation succeeded")
	}
	if _, err := Load(directory, "example"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("provisional state remains after failed install: %v", err)
	}
}

func TestVerifyCronScheduleDetectsDrift(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	manager := Manager{executor: executor, goos: "linux", uid: 1000, now: time.Now}
	state, err := manager.Install(context.Background(), directory, "example", "15 2 * * *", BackendCron, "/bin/resticctl", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Verify(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	executor.crontab = strings.Replace(executor.crontab, "'backup'", "'forget'", 1)
	if err := manager.Verify(context.Background(), state); !errors.Is(err, ErrDrift) {
		t.Fatalf("Verify error = %v, want drift", err)
	}
}

func TestVerifyCronSchedulePreservesReadError(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	manager := Manager{executor: executor, goos: "linux", uid: 1000, now: time.Now}
	state, err := manager.Install(context.Background(), directory, "example", "15 2 * * *", BackendCron, "/bin/resticctl", false)
	if err != nil {
		t.Fatal(err)
	}
	executor.crontabError = errors.New("crontab unavailable")
	err = manager.Verify(context.Background(), state)
	if err == nil || errors.Is(err, ErrDrift) || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("Verify error = %v, want operational read error", err)
	}
}

func TestRemoveLaunchdScheduleAlreadyUnloaded(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	manager := Manager{
		executor: executor, goos: "darwin", uid: 501,
		launchAgentsDir: filepath.Join(directory, "Library", "LaunchAgents"), now: time.Now,
	}
	state, err := manager.Install(context.Background(), directory, "mac", "5 1 * * *", BackendLaunchd, "/bin/resticctl", false)
	if err != nil {
		t.Fatal(err)
	}
	executor.launchctlOutput = []byte("Boot-out failed: 3: No such process")
	executor.launchctlError = errors.New("exit status 3")
	if err := manager.Remove(context.Background(), directory, "mac"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{state.JobFile, statePath(directory, target.ForProfile("mac"), ActionBackup)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("schedule file still exists at %s: %v", path, err)
		}
	}
}

func TestNoCrontabDetectionRequiresExpectedDiagnostic(t *testing.T) {
	if !isNoCrontab(1, []byte("no crontab for user")) {
		t.Fatal("expected missing crontab diagnostic was rejected")
	}
	for _, test := range []struct {
		code   int
		output string
	}{{1, "permission denied"}, {1, ""}, {2, "no crontab for user"}} {
		if isNoCrontab(test.code, []byte(test.output)) {
			t.Fatalf("exit %d output %q was treated as a missing crontab", test.code, test.output)
		}
	}
}

func TestLaunchdRejectsUnsupportedCronSyntax(t *testing.T) {
	manager := Manager{executor: &fakeExecutor{}, goos: "darwin", uid: 501, launchAgentsDir: t.TempDir(), now: time.Now}
	if _, err := manager.Install(context.Background(), t.TempDir(), "example", "*/5 * * * *", BackendLaunchd, "/bin/resticctl", false); err == nil {
		t.Fatal("launchd accepted a step expression")
	}
}

func TestNativeBackendsRejectCronDayFieldORSemantics(t *testing.T) {
	for _, test := range []struct {
		backend, goos string
	}{
		{BackendSystemd, "linux"},
		{BackendLaunchd, "darwin"},
	} {
		t.Run(test.backend, func(t *testing.T) {
			directory := t.TempDir()
			manager := NewManager(
				WithExecutor(&fakeExecutor{}),
				WithPlatform(test.goos, 501),
				WithSystemdDirs(filepath.Join(directory, "user"), filepath.Join(directory, "system")),
				WithLaunchAgentsDir(filepath.Join(directory, "launchd")),
			)
			_, err := manager.InstallSpec(context.Background(), Spec{
				Name: "example", Action: ActionBackup, Backend: test.backend,
				Executable: "/bin/resticctl", ConfigDir: directory,
				Expressions: []string{"0 0 1 * 1"}, Permission: PermissionUser,
				Enabled: true, Start: true, DryRun: true,
			})
			if err == nil || !strings.Contains(err.Error(), "OR semantics") {
				t.Fatalf("InstallSpec error = %v", err)
			}
		})
	}

	directory := t.TempDir()
	manager := NewManager(WithExecutor(&fakeExecutor{}), WithPlatform("linux", 1000))
	if _, err := manager.InstallSpec(context.Background(), Spec{
		Name: "example", Action: ActionBackup, Backend: BackendCron,
		Executable: "/bin/resticctl", ConfigDir: directory,
		Expressions: []string{"0 0 1 * 1"}, Permission: PermissionUser,
		Enabled: true, Start: true, DryRun: true,
	}); err != nil {
		t.Fatalf("cron backend rejected standard OR semantics: %v", err)
	}
}

func TestSystemdAcceptsWildcardDayForms(t *testing.T) {
	for _, expression := range []string{"0 0 ? * MON", "0 0 */1 * MON", "0 0 1,* * MON", "0 0 1 * */1"} {
		t.Run(expression, func(t *testing.T) {
			directory := t.TempDir()
			executor := &fakeExecutor{}
			manager := NewManager(WithExecutor(executor), WithPlatform("linux", 1000),
				WithSystemdDirs(filepath.Join(directory, "user"), filepath.Join(directory, "system")))
			state, err := manager.InstallSpec(context.Background(), Spec{
				Name: "example", Action: ActionBackup, Backend: BackendSystemd,
				Executable: "/bin/resticctl", ConfigDir: directory,
				Expressions: []string{expression}, Permission: PermissionUser, DryRun: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(state.Rendered, "OnCalendar=") {
				t.Fatal("rendered timer has no calendar")
			}
			if len(executor.executions) != 0 {
				t.Fatal("dry run invoked scheduler")
			}
		})
	}
}

func TestLaunchdRejectsNetworkRequirement(t *testing.T) {
	directory := t.TempDir()
	manager := NewManager(
		WithExecutor(&fakeExecutor{}), WithPlatform("darwin", 501),
		WithLaunchAgentsDir(filepath.Join(directory, "launchd")),
	)
	_, err := manager.InstallSpec(context.Background(), Spec{
		Name: "example", Action: ActionBackup, Backend: BackendLaunchd,
		Executable: "/bin/resticctl", ConfigDir: directory,
		Expressions: []string{"0 2 * * *"}, Permission: PermissionUser,
		Enabled: true, Start: true, Network: true, DryRun: true,
	})
	if err == nil || !strings.Contains(err.Error(), "network-availability") {
		t.Fatalf("InstallSpec error = %v", err)
	}
}

func TestSystemdUserInstallRendersMultipleCalendarsAndPolicies(t *testing.T) {
	directory := t.TempDir()
	units := filepath.Join(directory, "units")
	executable, err := filepath.Abs("/bin/resticctl")
	if err != nil {
		t.Fatal(err)
	}
	executor := &fakeExecutor{}
	manager := NewManager(
		WithExecutor(executor),
		WithPlatform("linux", 1000),
		WithSystemdDirs(units, filepath.Join(directory, "system")),
		WithClock(time.Now),
		WithEnvironmentPath(`/opt/restic/bin:/usr/bin:%h`),
	)
	state, err := manager.InstallSpec(context.Background(), Spec{
		Name:        "example",
		Action:      ActionCheck,
		Backend:     BackendSystemd,
		Executable:  "/bin/resticctl",
		ConfigDir:   directory,
		Expressions: []string{"0 2 * * *", "30 14 * * *"},
		Permission:  PermissionUser,
		Priority:    PriorityBackground,
		Log:         filepath.Join(directory, "check.log"),
		CatchUp:     true,
		Enabled:     true,
		Network:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := os.ReadFile(filepath.Join(units, nativeID(state)+".service"))
	if err != nil {
		t.Fatal(err)
	}
	timer, err := os.ReadFile(state.JobFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"ExecStart=" + systemdEscape(executable), "\"--action\" \"check\"", "Nice=10", "network-online.target", "StandardOutput=append:", `Environment="PATH=/opt/restic/bin:/usr/bin:%%h"`} {
		if !strings.Contains(string(service), expected) {
			t.Fatalf("service lacks %q:\n%s", expected, service)
		}
	}
	if strings.Count(string(timer), "OnCalendar=") != 2 || !strings.Contains(string(timer), "Persistent=true") {
		t.Fatalf("timer:\n%s", timer)
	}
	if err := manager.Verify(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	for _, execution := range executor.executions {
		if slices.Contains(execution.arguments, "start") || slices.Contains(execution.arguments, "--now") {
			t.Fatalf("no-start ran %#v", execution)
		}
	}
	if err := os.Remove(state.JobFile); err != nil {
		t.Fatal(err)
	}
	if err := manager.Verify(context.Background(), state); !errors.Is(err, ErrDrift) {
		t.Fatalf("missing systemd timer error = %v, want drift", err)
	}
}

func TestSystemdCommandPreservesLiteralDollars(t *testing.T) {
	manager := NewManager(WithEnvironmentPath("/opt/$tools/bin"))
	service, _, err := manager.renderSystemd("/backup/${CONFIG}", State{
		Profile: "example", Action: ActionBackup, Expressions: []string{"0 2 * * *"}, EnvironmentPath: "/opt/$tools/bin",
	}, "/opt/$tools/resticctl")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ExecStart="/opt/$$tools/resticctl"`,
		`"/backup/$${CONFIG}"`,
		`Environment="PATH=/opt/$tools/bin"`,
	} {
		if !strings.Contains(string(service), want) {
			t.Fatalf("service lacks %q:\n%s", want, service)
		}
	}
}

func TestRollbackRestoresPreviousBackendExecutableAndPath(t *testing.T) {
	directory := t.TempDir()
	units := filepath.Join(directory, "units")
	executor := &fakeExecutor{}
	oldManager := NewManager(
		WithExecutor(executor), WithPlatform("linux", 1000),
		WithSystemdDirs(units, filepath.Join(directory, "system")),
		WithEnvironmentPath("/old/bin:/usr/bin"), WithClock(time.Now),
	)
	oldState, err := oldManager.InstallSpec(context.Background(), Spec{
		Name: "example", Action: ActionBackup, Backend: BackendSystemd,
		Executable: "/old/resticctl", ConfigDir: directory, Expressions: []string{"0 2 * * *"},
		Permission: PermissionUser, Enabled: true, Start: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldDefinition, err := oldManager.installedDefinition(context.Background(), oldState)
	if err != nil {
		t.Fatal(err)
	}
	executor.crontabError = errors.New("crontab unavailable")
	newManager := NewManager(
		WithExecutor(executor), WithPlatform("linux", 1000),
		WithSystemdDirs(units, filepath.Join(directory, "system")),
		WithEnvironmentPath("/new/bin:/usr/bin"), WithClock(time.Now),
	)
	_, err = newManager.InstallSpec(context.Background(), Spec{
		Name: "example", Action: ActionBackup, Backend: BackendCron,
		Executable: "/new/resticctl", ConfigDir: directory, Expressions: []string{"0 3 * * *"},
		Permission: PermissionUser, Enabled: true, Start: true,
	})
	if err == nil {
		t.Fatal("backend change unexpectedly succeeded")
	}
	restored, err := Load(directory, "example")
	if err != nil {
		t.Fatal(err)
	}
	oldExecutable, err := filepath.Abs("/old/resticctl")
	if err != nil {
		t.Fatal(err)
	}
	if restored.Backend != BackendSystemd || restored.Executable != oldExecutable || restored.EnvironmentPath != "/old/bin:/usr/bin" {
		t.Fatalf("restored state = %#v", restored)
	}
	definition, err := oldManager.installedDefinition(context.Background(), restored)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(definition, oldDefinition) || definitionHash(definition) != restored.DefinitionHash {
		t.Fatalf("restored definition differs:\n%s", definition)
	}
}

func TestSystemdRemovalConvergesWhenUnitIsMissing(t *testing.T) {
	directory := t.TempDir()
	manager := NewManager(
		WithPlatform("linux", 1000), WithSystemdDirs(directory, directory),
		WithExecutor(executorFunc(func(_ context.Context, _ []byte, _ string, arguments ...string) ([]byte, error) {
			if slices.Contains(arguments, "disable") {
				return []byte("Unit resticctl-backup-example.timer does not exist"), errors.New("exit 1")
			}
			return nil, nil
		})),
	)
	state := State{Profile: "example", Action: ActionBackup, Backend: BackendSystemd, Permission: PermissionUser}
	if err := manager.removeSystemd(context.Background(), &state); err != nil {
		t.Fatal(err)
	}
}

func TestNativeRemovalAttemptsCleanupAfterCommandFailure(t *testing.T) {
	directory := t.TempDir()
	state := State{Profile: "example", Action: ActionBackup, Backend: BackendSystemd, Permission: PermissionUser}
	base := filepath.Join(directory, nativeID(state))
	for _, suffix := range []string{".timer", ".service"} {
		if err := os.WriteFile(base+suffix, []byte("unit"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manager := NewManager(
		WithPlatform("linux", 1000), WithSystemdDirs(directory, directory),
		WithExecutor(executorFunc(func(_ context.Context, _ []byte, _ string, arguments ...string) ([]byte, error) {
			if slices.Contains(arguments, "disable") {
				return []byte("permission denied"), errors.New("exit 1")
			}
			return []byte("reload failed"), errors.New("exit 2")
		})),
	)
	err := manager.removeSystemd(context.Background(), &state)
	if err == nil || !strings.Contains(err.Error(), "permission denied") || !strings.Contains(err.Error(), "reload failed") {
		t.Fatalf("removeSystemd error = %v", err)
	}
	for _, suffix := range []string{".timer", ".service"} {
		if _, statErr := os.Stat(base + suffix); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("unit %s was not removed: %v", suffix, statErr)
		}
	}
}

func TestLaunchdRemovalCleansFilesAfterUnloadFailure(t *testing.T) {
	directory := t.TempDir()
	launchAgents := filepath.Join(directory, "launchd")
	if err := os.MkdirAll(launchAgents, 0o700); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(
		WithPlatform("darwin", 501), WithLaunchAgentsDir(launchAgents),
		WithExecutor(&fakeExecutor{launchctlOutput: []byte("permission denied"), launchctlError: errors.New("exit 1")}),
	)
	state := State{Profile: "example", Action: ActionBackup, Backend: BackendLaunchd}
	jobFile, err := manager.launchdJobPath(state.Profile, state.Action)
	if err != nil {
		t.Fatal(err)
	}
	legacyFile := filepath.Join(directory, "schedules", launchdLabel(state.Profile, state.Action)+".plist")
	if err := os.MkdirAll(filepath.Dir(legacyFile), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{jobFile, legacyFile} {
		if err := os.WriteFile(path, []byte("job"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err = manager.removeLaunchd(context.Background(), directory, state)
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("removeLaunchd error = %v", err)
	}
	for _, path := range []string{jobFile, legacyFile} {
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("launchd file was not removed: %s: %v", path, statErr)
		}
	}
}

func TestWindowsRemovalConvergesWhenTaskAndDefinitionAreMissing(t *testing.T) {
	manager := NewManager(
		WithPlatform("windows", 0),
		WithExecutor(executorFunc(func(context.Context, []byte, string, ...string) ([]byte, error) {
			return []byte("ERROR: The system cannot find the file specified."), errors.New("exit 1")
		})),
	)
	state := State{Profile: "example", Action: ActionBackup, Backend: BackendWindows, JobFile: filepath.Join(t.TempDir(), "missing.xml")}
	if err := manager.removeWindows(context.Background(), &state); err != nil {
		t.Fatal(err)
	}
}

func TestInstallReconcilesBackendChange(t *testing.T) {
	directory := t.TempDir()
	units := filepath.Join(directory, "units")
	executor := &fakeExecutor{}
	manager := NewManager(
		WithExecutor(executor),
		WithPlatform("linux", 1000),
		WithSystemdDirs(units, filepath.Join(directory, "system")),
		WithClock(time.Now),
	)
	if _, err := manager.Install(context.Background(), directory, "example", "0 2 * * *", BackendCron, "/bin/resticctl", false); err != nil {
		t.Fatal(err)
	}
	state, err := manager.InstallSpec(context.Background(), Spec{
		Name: "example", Action: ActionBackup, Backend: BackendSystemd,
		Executable: "/bin/resticctl", ConfigDir: directory, Expressions: []string{"0 3 * * *"},
		Permission: PermissionUser, Enabled: true, Start: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if state.Backend != BackendSystemd || strings.Contains(executor.crontab, "resticctl:example:begin") {
		t.Fatalf("state=%#v crontab=%q", state, executor.crontab)
	}
	loaded, err := Load(directory, "example")
	if err != nil || loaded.Backend != BackendSystemd {
		t.Fatalf("loaded state=%#v error=%v", loaded, err)
	}
}

func TestWindowsDryRunRendersEveryScheduledActionWithoutChanges(t *testing.T) {
	for _, managed := range managedaction.All() {
		action := string(managed)
		t.Run(action, func(t *testing.T) {
			directory := t.TempDir()
			executor := &fakeExecutor{}
			manager := NewManager(WithExecutor(executor), WithPlatform("windows", 0), WithClock(time.Now))
			state, err := manager.InstallSpec(context.Background(), Spec{
				Name: "example", Action: action, Backend: BackendWindows,
				Executable: `C:\Tools\resticctl.exe`, ConfigDir: directory,
				Expressions: []string{"5 1 * * *"}, Permission: PermissionLoggedOn,
				User: "Example\\User", CatchUp: true, Enabled: true, DryRun: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(state.Rendered, "<Task") || !strings.Contains(state.Rendered, action) || !strings.Contains(state.Rendered, "<StartWhenAvailable>true</StartWhenAvailable>") {
				t.Fatalf("rendered task:\n%s", state.Rendered)
			}
			if len(executor.executions) != 0 {
				t.Fatalf("dry run executed commands: %#v", executor.executions)
			}
			if _, err := os.Stat(statePath(directory, target.ForProfile("example"), action)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("dry run wrote state: %v", err)
			}
		})
	}
}

func TestWindowsInstallDoesNotRunActionImmediately(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	manager := NewManager(WithExecutor(executor), WithPlatform("windows", 0), WithClock(time.Now))
	if _, err := manager.InstallSpec(context.Background(), Spec{
		Name: "example", Action: ActionBackup, Backend: BackendWindows,
		Executable: `C:\Tools\resticctl.exe`, ConfigDir: directory,
		Expressions: []string{"5 1 * * *"}, Permission: PermissionLoggedOn,
		Enabled: true, Start: true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, execution := range executor.executions {
		if slices.Contains(execution.arguments, "/Run") {
			t.Fatalf("installation ran the scheduled action: %#v", execution)
		}
	}
}

func TestWindowsJoinUsesWindowsCommandLineQuoting(t *testing.T) {
	arguments := windowsJoin([]string{`C:\Tools\resticctl.exe`, "--config-dir", `C:\Backup Data\config`})
	want := `C:\Tools\resticctl.exe --config-dir "C:\Backup Data\config"`
	if arguments != want {
		t.Fatalf("windowsJoin() = %q, want %q", arguments, want)
	}
}

func TestExplicitSystemCrontabIncludesUserAndMultipleExpressions(t *testing.T) {
	directory := t.TempDir()
	cronFile := filepath.Join(directory, "etc", "cron.d", "resticctl")
	manager := NewManager(WithExecutor(&fakeExecutor{}), WithPlatform("linux", 0), WithClock(time.Now))
	state, err := manager.InstallSpec(context.Background(), Spec{
		Name: "example", Action: ActionPrune, Backend: BackendCron,
		Executable: "/bin/resticctl", ConfigDir: directory,
		Expressions: []string{"0 1 * * *", "0 13 * * *"},
		Permission:  PermissionSystem, User: "backup", CronFile: cronFile,
		Enabled: true, Start: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(cronFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), " backup ") != 2 || !strings.Contains(string(data), "'--action' 'prune'") {
		t.Fatalf("system crontab:\n%s", data)
	}
	if err := manager.Verify(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cronFile); err != nil {
		t.Fatal(err)
	}
	if err := manager.Verify(context.Background(), state); !errors.Is(err, ErrDrift) {
		t.Fatalf("missing crontab file error = %v, want drift", err)
	}
}

func TestFakeInstallationCoversEveryBackendAndAction(t *testing.T) {
	backends := []struct{ backend, goos string }{
		{BackendCron, "linux"},
		{BackendLaunchd, "darwin"},
		{BackendSystemd, "linux"},
		{BackendWindows, "windows"},
	}
	actions := managedaction.All()
	for _, platform := range backends {
		for _, managed := range actions {
			action := string(managed)
			t.Run(platform.backend+"/"+action, func(t *testing.T) {
				directory := t.TempDir()
				executor := &fakeExecutor{}
				manager := NewManager(
					WithExecutor(executor), WithPlatform(platform.goos, 1000),
					WithLaunchAgentsDir(filepath.Join(directory, "launchd")),
					WithSystemdDirs(filepath.Join(directory, "systemd-user"), filepath.Join(directory, "systemd-system")),
					WithClock(time.Now),
				)
				state, err := manager.InstallSpec(context.Background(), Spec{
					Name: "example", Action: action, Backend: platform.backend,
					Executable: "/bin/resticctl", ConfigDir: directory,
					Expressions: []string{"5 1 * * *"}, Permission: PermissionUser,
					Enabled: true, Start: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				if state.Action != action || state.DefinitionHash == "" {
					t.Fatalf("state = %#v", state)
				}
				if len(executor.executions) == 0 {
					t.Fatal("installation did not use fake executor")
				}
			})
		}
	}
}

func TestCronToSystemdCalendar(t *testing.T) {
	for _, test := range []struct{ cron, calendar string }{
		{"@daily", "*-*-* 0:0:00"},
		{"@weekly", "Sun *-*-* 0:0:00"},
		{"15 2 * * 1-5", "Mon,Tue,Wed,Thu,Fri *-*-* 2:15:00"},
		{"*/15 2-4 * * *", "*-*-* 2,3,4:0,15,30,45:00"},
		{"0 6 1,15 JAN,MAR *", "*-1,3-1,15 6:0:00"},
		{"0 0 * * SUN,TUE,THU", "Sun,Tue,Thu *-*-* 0:0:00"},
	} {
		t.Run(test.cron, func(t *testing.T) {
			got, err := cronToOnCalendar(test.cron)
			if err != nil || got != test.calendar {
				t.Fatalf("calendar=%q, err=%v; want %q", got, err, test.calendar)
			}
		})
	}
	if _, err := cronToOnCalendar("invalid"); err == nil {
		t.Fatal("invalid cron accepted")
	}
}

func TestScheduleStateSeparatesDottedNames(t *testing.T) {
	directory := t.TempDir()
	backup := State{Profile: "photos.check", TargetType: TargetProfile, TargetName: "photos.check", Action: ActionBackup, Backend: BackendCron, Expression: "0 0 * * *", Installed: time.Now()}
	if err := writeState(directory, backup); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(directory, backup.Profile); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAction(directory, "photos", ActionCheck); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("uninstalled check: %v", err)
	}
	check := backup
	check.Profile, check.TargetName, check.Action = "photos", "photos", ActionCheck
	if err := writeState(directory, check); err != nil {
		t.Fatal(err)
	}
	if err := writeState(directory, backup); err != nil {
		t.Fatal(err)
	}
	states, err := List(directory, "")
	if err != nil || len(states) != 2 {
		t.Fatalf("states=%+v, err=%v", states, err)
	}
	if err := removeState(directory, "photos", ActionCheck); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(directory, backup.Profile); err != nil {
		t.Fatal("removing check damaged backup:", err)
	}
	if err := removeState(directory, backup.Profile, ActionBackup); err != nil {
		t.Fatal(err)
	}
	states, err = List(directory, "")
	if err != nil || len(states) != 0 {
		t.Fatalf("remaining states=%+v, err=%v", states, err)
	}
}

func TestCronEscapesPercentInLogPaths(t *testing.T) {
	manager := Manager{}
	state := State{Profile: "example", TargetName: "example", Action: ActionBackup, Expressions: []string{"0 0 * * *"}, Log: "/logs/backup%date.log"}
	definition, err := manager.renderCron(state, "/bin/resticctl", "/config")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(definition), "'/logs/backup\\%date.log'") {
		t.Fatalf("unescaped cron log path: %s", definition)
	}
}

func TestFlatScheduleFilesAreNotLoaded(t *testing.T) {
	directory := t.TempDir()
	root := filepath.Join(directory, "schedules")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"example.json", "v2+example+backup.json"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(`invalid JSON`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Load(directory, "example"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Load: %v", err)
	}
	states, err := List(directory, "")
	if err != nil || len(states) != 0 {
		t.Fatalf("List: %+v, %v", states, err)
	}
}
