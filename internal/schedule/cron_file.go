package schedule

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"resticctl/internal/configlock"
	"resticctl/internal/securefile"
)

func (manager Manager) renderCron(state State, executable, configDir string) ([]byte, error) {
	args := manager.jobArguments(executable, configDir, state)
	quoted := make([]string, len(args))
	for i, arg := range args {
		if strings.ContainsAny(arg, "\r\n\x00") {
			return nil, errors.New("scheduled command path contains an invalid character")
		}
		quoted[i] = strings.ReplaceAll(shellQuote(arg), "%", "\\%")
	}
	command := strings.Join(quoted, " ")
	if state.Priority == PriorityBackground {
		command = "nice -n 10 " + command
	}
	if state.Log != "" {
		command += " >> " + strings.ReplaceAll(shellQuote(state.Log), "%", "\\%") + " 2>&1"
	}
	user := ""
	if state.CronFile != "" && state.Permission == PermissionSystem {
		if state.User == "" {
			return nil, errors.New("system crontab requires --user")
		}
		if strings.ContainsFunc(state.User, unicode.IsSpace) || strings.HasPrefix(state.User, "#") {
			return nil, errors.New("system crontab user must be a single account name")
		}
		user = " " + state.User
	}
	// Cron has no separate activation step, so a job installed without
	// enabling or starting it stays in the managed block as comments.
	prefix := ""
	if !state.Enabled || !state.Start {
		prefix = cronDisabledPrefix
	}
	begin, end := cronMarkers(targetIdentity(state), state.Action)
	var b strings.Builder
	b.WriteString(begin + "\n")
	for _, expression := range state.Expressions {
		fmt.Fprintf(&b, "%s%s%s %s\n", prefix, expression, user, command)
	}
	if state.CatchUp {
		fmt.Fprintf(&b, "%s@reboot%s %s\n", prefix, user, command)
	}
	b.WriteString(end + "\n")
	return []byte(b.String()), nil
}

func (manager Manager) installCronFile(state State, executable, configDir string) error {
	if !filepath.IsAbs(state.CronFile) {
		return errors.New("explicit crontab path must be absolute")
	}
	if err := os.MkdirAll(filepath.Dir(state.CronFile), 0700); err != nil {
		return err
	}
	return configlock.With(state.CronFile+".resticctl.lock", func() error {
		return manager.installCronFileLocked(state, executable, configDir)
	})
}

func (manager Manager) installCronFileLocked(state State, executable, configDir string) error {
	current, err := os.ReadFile(state.CronFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cannot read crontab file: %w", err)
	}
	updated, err := withoutCronJob(string(current), targetIdentity(state), state.Action)
	if err != nil {
		return err
	}
	definition, err := manager.renderCron(state, executable, configDir)
	if err != nil {
		return err
	}
	if updated != "" && !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}
	return securefile.WriteAtomic(state.CronFile, append([]byte(updated), definition...))
}

func removeCronFile(path, name, action string) error {
	return configlock.With(path+".resticctl.lock", func() error { return removeCronFileLocked(path, name, action) })
}

func removeCronFileLocked(path, name, action string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	updated, err := withoutCronJob(string(data), name, action)
	if err != nil {
		return err
	}
	return securefile.WriteAtomic(path, []byte(updated))
}
