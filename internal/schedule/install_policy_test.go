package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installTestSpec(directory, backend string) Spec {
	path := "/usr/bin:/bin"
	return Spec{Name: "home", Action: ActionBackup, ConfigDir: directory, Executable: "/opt/resticctl/bin/resticctl", EnvironmentPath: &path,
		Backend: backend, Expressions: []string{"0 2 * * *"}, Permission: PermissionUser, Enabled: true, Start: true}
}

func TestLaunchdDisabledJobIsNotLoadedAtLogin(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	manager := NewManager(WithPlatform("darwin", 501), WithExecutor(executor), WithLaunchAgentsDir(filepath.Join(directory, "LaunchAgents")))
	spec := installTestSpec(directory, BackendLaunchd)
	spec.Enabled, spec.Start = false, false
	state, err := manager.InstallSpec(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(state.JobFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "<key>Disabled</key><true/>") {
		t.Fatalf("disabled job is loaded at login:\n%s", data)
	}
	for _, call := range executor.executions {
		if call.name == "launchctl" && len(call.arguments) > 0 && call.arguments[0] == "bootstrap" {
			t.Fatalf("disabled job was bootstrapped: %v", call.arguments)
		}
	}
	spec.Start = true
	if _, err := manager.InstallSpec(context.Background(), spec); err == nil {
		t.Fatal("launchd accepted starting a disabled job")
	}
}

func TestInstallRejectsPrincipalsTheBackendCannotRun(t *testing.T) {
	for _, test := range []struct {
		name, platform, backend, permission, user, cronFile string
		uid                                                 int
		valid                                               bool
	}{
		{name: "launchd system", platform: "darwin", backend: BackendLaunchd, permission: PermissionSystem, uid: 501},
		{name: "launchd user account", platform: "darwin", backend: BackendLaunchd, permission: PermissionUser, user: "root", uid: 501},
		{name: "user crontab system", platform: "linux", backend: BackendCron, permission: PermissionSystem, user: "root", uid: 1000},
		{name: "user crontab account", platform: "linux", backend: BackendCron, permission: PermissionUser, user: "root", uid: 1000},
		{name: "logged-on user outside Windows", platform: "linux", backend: BackendSystemd, permission: PermissionLoggedOn, uid: 1000},
		{name: "systemd account without system", platform: "linux", backend: BackendSystemd, permission: PermissionUser, user: "backup", uid: 1000},
		{name: "systemd account with whitespace", platform: "linux", backend: BackendSystemd, permission: PermissionSystem, user: "backup user"},
		{name: "systemd system account", platform: "linux", backend: BackendSystemd, permission: PermissionSystem, user: "backup", valid: true},
		{name: "system crontab file", platform: "linux", backend: BackendCron, permission: PermissionSystem, user: "backup", cronFile: "resticctl.cron", valid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			manager := NewManager(WithPlatform(test.platform, test.uid), WithExecutor(&fakeExecutor{}),
				WithLaunchAgentsDir(filepath.Join(directory, "LaunchAgents")), WithSystemdDirs(filepath.Join(directory, "user"), filepath.Join(directory, "system")))
			spec := installTestSpec(directory, test.backend)
			spec.Permission, spec.User, spec.DryRun = test.permission, test.user, true
			if test.cronFile != "" {
				spec.CronFile = filepath.Join(directory, test.cronFile)
			}
			state, err := manager.InstallSpec(context.Background(), spec)
			if test.valid && err != nil {
				t.Fatalf("rejected a supported principal: %v", err)
			}
			if !test.valid && err == nil {
				t.Fatalf("installed an unsupported principal:\n%s", state.Rendered)
			}
		})
	}
}

func TestInstallDeduplicatesEquivalentExpressions(t *testing.T) {
	directory := t.TempDir()
	executor := &fakeExecutor{}
	manager := NewManager(WithPlatform("linux", 1000), WithExecutor(executor))
	spec := installTestSpec(directory, BackendCron)
	spec.Expressions = []string{"@daily", "0 0 * * *", "0 3 * * *"}
	state, err := manager.InstallSpec(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(state.Expressions, "|") != "0 0 * * *|0 3 * * *" {
		t.Fatalf("expressions = %q", state.Expressions)
	}
	if count := strings.Count(executor.crontab, "\n0 0 * * * "); count != 1 {
		t.Fatalf("crontab has %d midnight lines:\n%s", count, executor.crontab)
	}
}

func TestInstallResolvesRelativeLogPath(t *testing.T) {
	directory := t.TempDir()
	manager := NewManager(WithPlatform("linux", 1000), WithExecutor(&fakeExecutor{}), WithSystemdDirs(filepath.Join(directory, "user"), filepath.Join(directory, "system")))
	spec := installTestSpec(directory, BackendSystemd)
	spec.Log, spec.DryRun = filepath.Join("logs", "backup.log"), true
	state, err := manager.InstallSpec(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs(spec.Log)
	if err != nil {
		t.Fatal(err)
	}
	if state.Log != want || !strings.Contains(state.Rendered, "StandardOutput=append:"+want+"\n") {
		t.Fatalf("log = %q, want %q:\n%s", state.Log, want, state.Rendered)
	}
}

func TestCronInactiveJobIsInstalledCommentedOut(t *testing.T) {
	for _, test := range []struct {
		name           string
		enabled, start bool
	}{
		{"no enable", false, false},
		{"no start", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			executor := &fakeExecutor{}
			manager := NewManager(WithPlatform("linux", 1000), WithExecutor(executor))
			spec := installTestSpec(directory, BackendCron)
			spec.Enabled, spec.Start, spec.CatchUp = test.enabled, test.start, true
			state, err := manager.InstallSpec(context.Background(), spec)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(executor.crontab, "\n") {
				if line != "" && !strings.HasPrefix(line, "#") {
					t.Fatalf("inactive job has an active cron line %q:\n%s", line, executor.crontab)
				}
			}
			if !strings.Contains(executor.crontab, "\n# disabled: 0 2 * * * ") || !strings.Contains(executor.crontab, "\n# disabled: @reboot ") {
				t.Fatalf("inactive job lines are missing:\n%s", executor.crontab)
			}
			if err := manager.Verify(context.Background(), state); err != nil {
				t.Fatalf("inactive job reported drift: %v", err)
			}
			executor.crontab = strings.ReplaceAll(executor.crontab, "# disabled: ", "")
			if err := manager.Verify(context.Background(), state); !errors.Is(err, ErrDrift) {
				t.Fatalf("re-enabled crontab line was not reported as drift: %v", err)
			}
		})
	}
}
