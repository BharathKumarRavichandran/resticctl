package schedule

import (
	"context"
	"errors"
	"fmt"
	"os"
	osuser "os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/robfig/cron/v3"

	"resticctl/internal/cronexpr"
	"resticctl/internal/securefile"
)

func nativeID(state State) string {
	return "resticctl-" + state.Action + "-" + targetIdentity(state)
}

// systemdUnitID escapes '+' as systemd-escape does; unit names cannot contain it.
func systemdUnitID(state State) string {
	return strings.ReplaceAll(nativeID(state), "+", `\x2b`)
}

func (manager Manager) systemdDir(state State) string {
	if state.Permission == PermissionSystem {
		return manager.systemdSystemDir
	}
	return manager.systemdUserDir
}

func systemdEscape(value string) string {
	return strconv.Quote(strings.ReplaceAll(value, "%", "%%"))
}

func cronToOnCalendar(expression string) (string, error) {
	fields, err := cronexpr.Fields(expression)
	if err != nil {
		return "", err
	}
	parsed, err := cron.ParseStandard(strings.Join(fields, " "))
	if err != nil {
		return "", err
	}
	calendar := parsed.(*cron.SpecSchedule)
	values := func(field string, mask uint64, first, last int) string {
		if field == "*" {
			return "*"
		}
		var selected []string
		for value := first; value <= last; value++ {
			if mask&(uint64(1)<<value) != 0 {
				selected = append(selected, strconv.Itoa(value))
			}
		}
		return strings.Join(selected, ",")
	}
	weekday := ""
	if fields[4] != "*" {
		names := []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
		var selected []string
		for day, name := range names {
			if calendar.Dow&(uint64(1)<<day) != 0 {
				selected = append(selected, name)
			}
		}
		weekday = strings.Join(selected, ",") + " "
	}
	date := "*-" + values(fields[3], calendar.Month, 1, 12) + "-" + values(fields[2], calendar.Dom, 1, 31)
	clock := values(fields[1], calendar.Hour, 0, 23) + ":" + values(fields[0], calendar.Minute, 0, 59) + ":00"
	return weekday + date + " " + clock, nil
}

func (manager Manager) renderSystemd(configDir string, state State, executable string) ([]byte, []byte, error) {
	args := scheduledArguments(executable, configDir, state)
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = systemdEscape(strings.ReplaceAll(arg, "$", "$$"))
	}
	var service strings.Builder
	service.WriteString("[Unit]\nDescription=resticctl " + state.Action + " for " + state.Profile + "\n")
	if state.Network {
		service.WriteString("Wants=network-online.target\nAfter=network-online.target\n")
	}
	if state.ACPower {
		service.WriteString("ConditionACPower=true\n")
	}
	service.WriteString("[Service]\nType=oneshot\nExecStart=" + strings.Join(quoted, " ") + "\n")
	if state.EnvironmentPath != "" {
		service.WriteString("Environment=" + systemdEscape("PATH="+state.EnvironmentPath) + "\n")
	}
	if state.User != "" && state.Permission == PermissionSystem {
		service.WriteString("User=" + strings.ReplaceAll(state.User, "%", "%%") + "\n")
	}
	if state.Priority == PriorityBackground {
		service.WriteString("Nice=10\nIOSchedulingClass=idle\n")
	}
	if state.Log != "" {
		logPath := strings.ReplaceAll(state.Log, "%", "%%")
		service.WriteString("StandardOutput=append:" + logPath + "\nStandardError=append:" + logPath + "\n")
	}
	var timer strings.Builder
	timer.WriteString("[Unit]\nDescription=Timer for " + systemdUnitID(state) + "\n[Timer]\n")
	for _, expression := range state.Expressions {
		calendar, err := cronToOnCalendar(expression)
		if err != nil {
			return nil, nil, err
		}
		timer.WriteString("OnCalendar=" + calendar + "\n")
	}
	if state.CatchUp {
		timer.WriteString("Persistent=true\n")
	}
	timer.WriteString("Unit=" + systemdUnitID(state) + ".service\n[Install]\nWantedBy=timers.target\n")
	return []byte(service.String()), []byte(timer.String()), nil
}

func (manager Manager) installSystemd(ctx context.Context, configDir string, state *State, executable string) error {
	service, timer, err := manager.renderSystemd(configDir, *state, executable)
	if err != nil {
		return err
	}
	dir := filepath.Dir(state.JobFile)
	if !filepath.IsAbs(dir) {
		return errors.New("systemd unit directory must be absolute")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	base := strings.TrimSuffix(state.JobFile, ".timer")
	servicePath, timerPath := base+".service", base+".timer"
	if err := securefile.WriteAtomic(servicePath, service); err != nil {
		return err
	}
	if err := securefile.WriteAtomic(timerPath, timer); err != nil {
		_ = os.Remove(servicePath)
		return err
	}
	state.JobFile = timerPath
	args := systemctlArguments(*state)
	if _, err := manager.executor.Run(ctx, nil, "systemctl", append(args, "daemon-reload")...); err != nil {
		return err
	}
	unit := filepath.Base(timerPath)
	enableAction := "disable"
	if state.Enabled {
		enableAction = "enable"
	}
	if _, err := manager.executor.Run(ctx, nil, "systemctl", append(args, enableAction, unit)...); err != nil {
		return err
	}
	startAction := "stop"
	if state.Start {
		startAction = "start"
	}
	_, err = manager.executor.Run(ctx, nil, "systemctl", append(args, startAction, unit)...)
	return err
}

func (manager Manager) removeSystemd(ctx context.Context, state *State) error {
	base := strings.TrimSuffix(state.JobFile, ".timer")
	if state.JobFile == "" {
		base = filepath.Join(manager.systemdDir(*state), systemdUnitID(*state))
	}
	args := systemctlArguments(*state)
	var cleanupErrors []error
	output, err := manager.executor.Run(ctx, nil, "systemctl", append(args, "disable", "--now", filepath.Base(base)+".timer")...)
	if err != nil && !systemdUnitNotFound(output) {
		cleanupErrors = append(cleanupErrors, commandError("disable systemd timer", output, err))
	}
	for _, suffix := range []string{".timer", ".service"} {
		if err := os.Remove(base + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("cannot remove systemd unit %s: %w", base+suffix, err))
		}
	}
	output, err = manager.executor.Run(ctx, nil, "systemctl", append(args, "daemon-reload")...)
	if err != nil {
		cleanupErrors = append(cleanupErrors, commandError("reload systemd units", output, err))
	}
	return errors.Join(cleanupErrors...)
}

func systemdUnitNotFound(output []byte) bool {
	message := strings.ToLower(string(output))
	return strings.Contains(message, "not loaded") || strings.Contains(message, "not found") ||
		strings.Contains(message, "does not exist") || strings.Contains(message, "no such file")
}

func systemctlArguments(state State) []string {
	if state.Permission == PermissionSystem {
		return nil
	}
	return []string{"--user"}
}

func (manager Manager) renderWindows(configDir string, state State, executable string) ([]byte, error) {
	args := scheduledArguments(executable, configDir, state)
	triggers, err := windowsTriggers(state.Expressions)
	if err != nil {
		return nil, err
	}
	runLevel := "LeastPrivilege"
	logonType := "InteractiveToken"
	user := state.User
	if state.Permission == PermissionSystem {
		user = "SYSTEM"
		runLevel = "HighestAvailable"
		logonType = "ServiceAccount"
	}
	if user == "" {
		current, err := osuser.Current()
		if err != nil {
			return nil, fmt.Errorf("cannot resolve Windows task account: %w", err)
		}
		user = current.Username
	}
	priority := "5"
	if state.Priority == PriorityBackground {
		priority = "7"
	}
	command, arguments := executable, windowsJoin(args[1:])
	if state.Log != "" || state.EnvironmentPath != "" {
		command = "powershell.exe"
		parts := make([]string, len(args))
		for i, arg := range args {
			parts[i] = "'" + strings.ReplaceAll(arg, "'", "''") + "'"
		}
		script := "$ErrorActionPreference = 'Stop'; "
		if state.EnvironmentPath != "" {
			script += "$env:PATH = '" + strings.ReplaceAll(state.EnvironmentPath, "'", "''") + "'; "
		}
		script += "& " + strings.Join(parts, " ")
		if state.Log != "" {
			script += " *>> '" + strings.ReplaceAll(state.Log, "'", "''") + "'"
		}
		script += "; exit $LASTEXITCODE"
		arguments = windowsJoin([]string{"-NoProfile", "-NonInteractive", "-Command", script})
	}
	content := fmt.Sprintf(`<?xml version="1.0"?>
<Task xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task" version="1.4"><Principals><Principal><UserId>%s</UserId><LogonType>%s</LogonType><RunLevel>%s</RunLevel></Principal></Principals>
<Triggers>%s</Triggers>
<Settings><Priority>%s</Priority><DisallowStartIfOnBatteries>%t</DisallowStartIfOnBatteries><RunOnlyIfNetworkAvailable>%t</RunOnlyIfNetworkAvailable><StartWhenAvailable>%t</StartWhenAvailable><Enabled>%t</Enabled></Settings>
<Actions><Exec><Command>%s</Command><Arguments>%s</Arguments></Exec></Actions></Task>
`, xmlText(user), logonType, runLevel, triggers, priority, state.ACPower, state.Network, state.CatchUp, state.Enabled, xmlText(command), xmlText(arguments))
	return []byte(content), nil
}

func windowsTriggers(expressions []string) (string, error) {
	var triggers strings.Builder
	for _, expression := range expressions {
		fields := strings.Fields(expression)
		if len(fields) != 5 {
			return "", errors.New("Windows backend requires five-field cron expressions")
		}
		if fields[2] != "*" || fields[3] != "*" || fields[4] != "*" {
			return "", errors.New("Windows backend currently supports portable daily/hourly calendar fields only")
		}
		minute, err := strconv.Atoi(fields[0])
		if err != nil {
			return "", errors.New("Windows backend requires a numeric minute")
		}
		hour, repetition, err := windowsHour(fields[1])
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&triggers, "<CalendarTrigger><StartBoundary>2000-01-01T%02d:%02d:00</StartBoundary>%s<ScheduleByDay><DaysInterval>1</DaysInterval></ScheduleByDay></CalendarTrigger>", hour, minute, repetition)
	}
	return triggers.String(), nil
}

func windowsHour(field string) (int, string, error) {
	if field == "*" {
		return 0, "<Repetition><Interval>PT1H</Interval></Repetition>", nil
	}
	hour, err := strconv.Atoi(field)
	if err != nil {
		return 0, "", errors.New("Windows backend requires a numeric hour or *")
	}
	return hour, "", nil
}

func windowsJoin(arguments []string) string {
	quoted := make([]string, len(arguments))
	for i, argument := range arguments {
		quoted[i] = windowsQuote(argument)
	}
	return strings.Join(quoted, " ")
}

// windowsQuote applies the CommandLineToArgvW quoting rules used by task
// scheduler when it starts an executable. strconv.Quote uses Go string
// escaping, which would pass literal backslashes to the Windows process.
func windowsQuote(argument string) string {
	if argument != "" && !strings.ContainsAny(argument, " \t\"") {
		return argument
	}
	var output strings.Builder
	output.WriteByte('"')
	backslashes := 0
	for _, character := range argument {
		if character == '\\' {
			backslashes++
			continue
		}
		if character == '"' {
			output.WriteString(strings.Repeat("\\", backslashes*2+1))
			output.WriteRune(character)
			backslashes = 0
			continue
		}
		output.WriteString(strings.Repeat("\\", backslashes))
		output.WriteRune(character)
		backslashes = 0
	}
	output.WriteString(strings.Repeat("\\", backslashes*2))
	output.WriteByte('"')
	return output.String()
}

func (manager Manager) installWindows(ctx context.Context, configDir string, state *State, executable string) error {
	definition, err := manager.renderWindows(configDir, *state, executable)
	if err != nil {
		return err
	}
	path := state.JobFile
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := securefile.WriteAtomic(path, definition); err != nil {
		return err
	}
	state.JobFile = path
	output, err := manager.executor.Run(ctx, nil, "schtasks", "/Create", "/TN", `\resticctl\`+nativeID(*state), "/XML", path, "/F")
	if err != nil {
		return commandError("install Windows task", output, err)
	}
	return nil
}

func (manager Manager) removeWindows(ctx context.Context, state *State) error {
	output, err := manager.executor.Run(ctx, nil, "schtasks", "/Delete", "/TN", `\resticctl\`+nativeID(*state), "/F")
	var cleanupErrors []error
	if err != nil && !windowsTaskNotFound(output) {
		cleanupErrors = append(cleanupErrors, commandError("remove Windows task", output, err))
	}
	if state.JobFile != "" {
		if err := os.Remove(state.JobFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("cannot remove Windows task definition %s: %w", state.JobFile, err))
		}
	}
	return errors.Join(cleanupErrors...)
}

func windowsTaskNotFound(output []byte) bool {
	message := strings.ToLower(string(output))
	return strings.Contains(message, "cannot find the file specified") ||
		strings.Contains(message, "cannot find the task") || strings.Contains(message, "does not exist")
}

func (manager Manager) nativeDefinition(state State) ([]byte, error) {
	if state.JobFile == "" {
		return nil, fmt.Errorf("%w: job file is missing", errDefinitionDrift)
	}
	definition, err := os.ReadFile(state.JobFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: job file is missing: %s", errDefinitionDrift, state.JobFile)
		}
		return nil, err
	}
	if state.Backend == BackendSystemd {
		servicePath := strings.TrimSuffix(state.JobFile, ".timer") + ".service"
		service, serviceErr := os.ReadFile(servicePath)
		if serviceErr != nil {
			if errors.Is(serviceErr, os.ErrNotExist) {
				return nil, fmt.Errorf("%w: service file is missing: %s", errDefinitionDrift, servicePath)
			}
			return nil, serviceErr
		}
		definition = append(service, definition...)
	}
	return definition, nil
}

func (manager Manager) verifyNative(ctx context.Context, state State) error {
	args := systemctlArguments(state)
	unit := filepath.Base(state.JobFile)
	output, err := manager.executor.Run(ctx, nil, "systemctl", append(args, "is-enabled", unit)...)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	status := strings.TrimSpace(string(output))
	enabled := status == "enabled" || status == "enabled-runtime"
	disabled := status == "disabled" || status == "static" || status == "indirect" || status == "linked" || status == "linked-runtime"
	if (state.Enabled && (!enabled || err != nil)) || (!state.Enabled && !disabled) {
		return fmt.Errorf("%w: systemd timer enabled state is %q, expected enabled=%t", ErrDrift, status, state.Enabled)
	}
	output, err = manager.executor.Run(ctx, nil, "systemctl", append(args, "is-active", unit)...)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	status = strings.TrimSpace(string(output))
	if (state.Start && (status != "active" || err != nil)) || (!state.Start && status != "inactive" && status != "failed") {
		return fmt.Errorf("%w: systemd timer active state is %q, expected active=%t", ErrDrift, status, state.Start)
	}
	return nil
}
