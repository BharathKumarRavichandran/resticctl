package schedule

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	TargetProfile      = "profile"
	TargetGroup        = "group"
	PermissionUser     = "user"
	PermissionLoggedOn = "logged-on-user"
	PermissionSystem   = "system"
	PriorityNormal     = "normal"
	PriorityBackground = "background"
	LockFail           = "fail"
	LockWait           = "wait"
)

// Spec describes a portable scheduled action. Expressions use normalized
// five-field cron syntax; backends may reject constructs they cannot preserve.
type Spec struct {
	Name            string
	TargetType      string
	Action          string
	Backend         string
	Executable      string
	EnvironmentPath *string
	ConfigDir       string
	Expressions     []string
	CatchUp         bool
	Prune           bool
	Enabled         bool
	Start           bool
	Permission      string
	CronFile        string
	User            string
	Priority        string
	Log             string
	LockMode        string
	LockWait        string
	Network         bool
	ACPower         bool
	DryRun          bool
}

func (spec Spec) validatePolicy() error {
	for _, value := range []string{spec.CronFile, spec.User, spec.Log} {
		if strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("schedule path or user contains an invalid character")
		}
	}
	if spec.Permission != "" && spec.Permission != PermissionUser && spec.Permission != PermissionLoggedOn && spec.Permission != PermissionSystem {
		return valueError("permission", spec.Permission)
	}
	if spec.Priority != "" && spec.Priority != PriorityNormal && spec.Priority != PriorityBackground {
		return valueError("priority", spec.Priority)
	}
	if spec.LockMode != "" && spec.LockMode != LockFail && spec.LockMode != LockWait {
		return valueError("lock mode", spec.LockMode)
	}
	if spec.LockWait != "" {
		d, err := time.ParseDuration(spec.LockWait)
		if err != nil || d <= 0 {
			return valueError("lock wait", spec.LockWait)
		}
	}
	if spec.LockMode != LockWait && spec.LockWait != "" {
		return errors.New("lock wait requires lock mode wait")
	}
	return nil
}

// systemdUserName matches the portable account names systemd accepts for User=.
var systemdUserName = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*\$?|[0-9]+)$`)

// validatePrincipal rejects principals the backend cannot express, which it
// would otherwise silently replace with the installing user.
func (spec Spec) validatePrincipal(backend string) error {
	permission := defaultString(spec.Permission, PermissionUser)
	userCrontab := backend == BackendCron && spec.CronFile == ""
	switch {
	case permission == PermissionLoggedOn && backend != BackendWindows:
		return fmt.Errorf("permission %s is only supported by Windows Task Scheduler", permission)
	case permission == PermissionSystem && (backend == BackendLaunchd || userCrontab):
		return fmt.Errorf("%s cannot run a system schedule; use systemd, Task Scheduler, or --crontab-file", backendLabel(backend, userCrontab))
	case spec.User != "" && (backend == BackendLaunchd || userCrontab):
		return fmt.Errorf("%s always runs as the installing user; --user is not supported", backendLabel(backend, userCrontab))
	case spec.User != "" && backend == BackendSystemd && permission != PermissionSystem:
		return errors.New("systemd --user requires --permission system")
	case spec.User != "" && backend == BackendSystemd && !systemdUserName.MatchString(spec.User):
		return fmt.Errorf("systemd user %s is not a valid account name", quote(spec.User))
	}
	return nil
}

func backendLabel(backend string, userCrontab bool) string {
	if userCrontab {
		return "the user crontab"
	}
	return backend
}

type scheduleValueError struct{ field, value string }

func (e scheduleValueError) Error() string {
	return "unsupported schedule " + e.field + " " + quote(e.value)
}
func valueError(field, value string) error {
	return scheduleValueError{field: field, value: value}
}

func quote(value string) string {
	return `"` + value + `"`
}

// WithSystemdDirs overrides unit directories, primarily for fake installations.
func WithSystemdDirs(user, system string) Option {
	return func(manager *Manager) {
		manager.systemdUserDir = user
		manager.systemdSystemDir = system
	}
}
