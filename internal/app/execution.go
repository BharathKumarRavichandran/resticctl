package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	managedaction "resticctl/internal/action"
	"resticctl/internal/cronexpr"
	"resticctl/internal/profile"
	"resticctl/internal/runstatus"
	"resticctl/internal/schedule"
)

// RunBackup executes a backup and records non-dry-run status.
func (service *Service) RunBackup(ctx context.Context, configDir string, configured profile.Profile, dryRun bool, output io.Writer) error {
	return service.RunAction(ctx, configDir, configured, managedaction.Backup, dryRun, false, output)
}

func (service *Service) RunForget(ctx context.Context, configDir string, configured profile.Profile, dryRun, prune bool) error {
	return service.RunAction(ctx, configDir, configured, managedaction.Forget, dryRun, prune, nil)
}

func (service *Service) RunCheck(ctx context.Context, configDir string, configured profile.Profile) error {
	return service.RunAction(ctx, configDir, configured, managedaction.Check, false, false, nil)
}

// RunAction applies policy and recording to the shared managed-action dispatcher.
func (service *Service) RunAction(ctx context.Context, configDir string, configured profile.Profile, action string, dryRun, prune bool, output io.Writer) error {
	dryRun = dryRun || configuredDryRun(configured, action)
	if err := validateActionOptions(action, dryRun, prune); err != nil {
		return err
	}
	remote := actionIsRemote(configured, action)
	prepare := func(runner Runner) (func(context.Context) error, error) {
		run, err := service.actionWorkflow(configDir, runner, configured, action, dryRun, prune, output)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) error {
			if err := service.recoverRepositoryLocks(ctx, runner, configured, dryRun); err != nil {
				return err
			}
			return run(ctx)
		}, nil
	}
	if !dryRun && isScheduledExecution(ctx) {
		// Like ScheduledRun, record outside host policy so scheduled rejections reach status and monitoring.
		return service.recordRun(ctx, configDir, configured, action, output, func(recordCtx context.Context) error {
			return service.runWithPolicy(recordCtx, configured, remote, func(runCtx context.Context, runner Runner) error {
				operation, err := prepare(runner)
				if err != nil {
					return err
				}
				return operation(runCtx)
			})
		})
	}
	return service.runWithPolicy(ctx, configured, remote, func(runCtx context.Context, runner Runner) error {
		operation, err := prepare(runner)
		if err != nil {
			return err
		}
		if dryRun {
			return operation(runCtx)
		}
		return service.recordRun(runCtx, configDir, configured, action, output, operation)
	})
}

func validateActionOptions(action string, dryRun, prune bool) error {
	capabilities := managedaction.Action(action).Capabilities()
	if !capabilities.Recordable {
		return fmt.Errorf("unsupported managed action %q", action)
	}
	if dryRun && !capabilities.DryRun {
		return fmt.Errorf("%s does not support dry run", action)
	}
	if prune && !capabilities.Prune {
		return fmt.Errorf("%s does not support the prune option", action)
	}
	return nil
}

func actionIsRemote(configured profile.Profile, action string) bool {
	remote := repositoryIsRemote(configured.Repository)
	if action == managedaction.Copy {
		for _, target := range configured.Copies {
			remote = remote || repositoryIsRemote(target.Repository)
		}
	}
	return remote
}

// actionWorkflow validates capabilities before returning the executable operation.
func (service *Service) actionWorkflow(configDir string, runner Runner, configured profile.Profile, action string, dryRun, prune bool, output io.Writer) (func(context.Context) error, error) {
	switch action {
	case managedaction.Backup:
		capable, ok := runner.(BackupRunner)
		if !ok {
			return nil, errors.New("runner does not support backup workflows")
		}
		if err := validateBackupCapabilities(capable, configured); err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { return Backup(ctx, capable, configured, dryRun, output) }, nil
	case managedaction.Forget:
		return func(ctx context.Context) error { return Forget(ctx, runner, configured, dryRun, prune) }, nil
	case managedaction.Check:
		return func(ctx context.Context) error { return Check(ctx, runner, configured) }, nil
	case managedaction.Prune:
		var args []string
		if dryRun {
			args = []string{"--dry-run"}
		}
		return func(ctx context.Context) error { return RunRestic(ctx, runner, configured, action, args) }, nil
	case managedaction.Copy:
		capable, ok := runner.(CopyRunner)
		if !ok {
			return nil, errors.New("runner does not support copy workflows")
		}
		targets := configured.CopyTargetNames()
		if len(targets) == 0 {
			return nil, errors.New("profile has no copy targets")
		}
		for _, name := range targets {
			if err := validateCopyCapabilities(capable, configured.Copies[name]); err != nil {
				return nil, err
			}
		}
		return func(ctx context.Context) error {
			var failures []error
			for _, name := range targets {
				if err := service.copyTarget(ctx, configDir, capable, configured, name, dryRun, output); err != nil {
					failures = append(failures, fmt.Errorf("copy target %s: %w", name, err))
					if ctx.Err() != nil {
						break
					}
				}
			}
			return errors.Join(failures...)
		}, nil
	default:
		return nil, fmt.Errorf("unsupported managed action %q", action)
	}
}

func (service *Service) RunCopy(ctx context.Context, configDir string, backupProfile profile.Profile, target string, dryRun bool, output io.Writer) error {
	dryRun = dryRun || configuredDryRun(backupProfile, managedaction.Copy)
	configured, ok := backupProfile.Copies[target]
	if !ok {
		return fmt.Errorf("profile %s has no copy target %q", backupProfile.Name, target)
	}
	remote := repositoryIsRemote(backupProfile.Repository) || repositoryIsRemote(configured.Repository)
	return service.runWithPolicy(ctx, backupProfile, remote, func(runCtx context.Context, runner Runner) error {
		capable, ok := runner.(CopyRunner)
		if !ok {
			return errors.New("runner does not support copy workflows")
		}
		if err := validateCopyCapabilities(capable, configured); err != nil {
			return err
		}
		if dryRun {
			if err := service.recoverRepositoryLocks(runCtx, runner, backupProfile, true); err != nil {
				return err
			}
			return service.copyTarget(runCtx, configDir, capable, backupProfile, target, true, output)
		}
		recorder, err := runstatus.BeginCopyTarget(configDir, backupProfile.Name, target, service.Now())
		if err != nil {
			return err
		}
		return service.finishRecordedRun(runCtx, recorder, backupProfile, output, func(ctx context.Context) error {
			if err := service.recoverRepositoryLocks(ctx, runner, backupProfile, false); err != nil {
				return err
			}
			return Copy(ctx, capable, backupProfile, target, false)
		})
	})
}

// RunRecordedRestic executes a raw monitored action while preserving the same
// status, warning, and notification semantics as first-class commands.
func (service *Service) RunRecordedRestic(ctx context.Context, configDir string, backupProfile profile.Profile, command string, arguments []string, output io.Writer) error {
	if err := validateRawRestic(command, arguments); err != nil {
		return err
	}
	return service.runWithPolicy(ctx, backupProfile, repositoryIsRemote(backupProfile.Repository), func(runCtx context.Context, runner Runner) error {
		if command == "backup" && backupProfile.Monitoring.BackupStatistics {
			if _, ok := runner.(ResultRunner); !ok {
				return errors.New("runner does not support backup statistics")
			}
		}
		actualArguments := append([]string(nil), backupProfile.ResticArgs...)
		actualArguments = append(actualArguments, configuredResticArguments(backupProfile, command, arguments)...)
		dryRun := hasDryRunOption(actualArguments)
		run := func(ctx context.Context) error {
			if err := service.recoverRepositoryLocks(ctx, runner, backupProfile, dryRun); err != nil {
				return err
			}
			return RunRestic(ctx, runner, backupProfile, command, arguments)
		}
		if dryRun {
			return run(runCtx)
		}
		return service.recordRun(runCtx, configDir, backupProfile, command, output, run)
	})
}

func (service *Service) runWithPolicy(ctx context.Context, backupProfile profile.Profile, remote bool, run func(context.Context, Runner) error) error {
	return service.Policy.Run(ctx, backupProfile.Runtime, isScheduledExecution(ctx), remote, func(runCtx context.Context) error {
		runner, err := service.NewRunner()
		if err != nil {
			return err
		}
		return run(runCtx, runner)
	})
}

func repositoryIsRemote(repository string) bool {
	if strings.HasPrefix(repository, "local:") {
		return false
	}
	if filepath.IsAbs(repository) || strings.HasPrefix(repository, ".") {
		return false
	}
	return strings.Contains(repository, ":")
}

func (service *Service) recoverRepositoryLocks(ctx context.Context, runner Runner, backupProfile profile.Profile, dryRun bool) error {
	policy := backupProfile.Runtime.RepositoryLockRecovery
	if policy == nil || !policy.Enabled {
		return nil
	}
	recoverer, ok := runner.(RepositoryLockRecoverer)
	if !ok {
		return errors.New("runner does not support repository lock recovery")
	}
	minimumAge, err := time.ParseDuration(policy.MinAge)
	if err != nil || minimumAge <= 0 {
		return errors.New("repository lock recovery has an invalid minimum age")
	}
	if err := recoverer.RecoverRepositoryLocks(ctx, resticConfig(backupProfile), minimumAge, dryRun || policy.DryRun, service.Now()); err != nil {
		return fmt.Errorf("recover repository locks: %w", err)
	}
	return nil
}

func configuredDryRun(backupProfile profile.Profile, command string) bool {
	return backupProfile.CommandDryRun(command)
}

func hasDryRunOption(arguments []string) bool {
	return profile.DryRunEnabled(arguments)
}

// ScheduledRun verifies and runs an overdue scheduled action.
func (service *Service) ScheduledRun(ctx context.Context, manager schedule.Manager, configDir string, backupProfile profile.Profile, action string, output io.Writer) (bool, error) {
	if action == managedaction.Backup {
		if err := profile.ValidateScheduledBackup(backupProfile); err != nil {
			return false, err
		}
	}
	state, err := schedule.LoadAction(configDir, backupProfile.Name, action)
	if err != nil {
		return false, err
	}
	if err := manager.Verify(ctx, state); err != nil {
		return false, err
	}
	if configuredDryRun(backupProfile, action) {
		return false, fmt.Errorf("scheduled %s cannot use a configured Restic dry-run option", action)
	}
	wait, err := scheduleLockWait(state)
	if err != nil {
		return false, err
	}
	recorder, due, err := runstatus.BeginActionIf(ctx, configDir, backupProfile.Name, action, wait, service.Now, service.scheduleDue(state))
	if err != nil || !due {
		return due, err
	}
	remote := actionIsRemote(backupProfile, action)
	return true, service.finishRecordedRun(ctx, recorder, backupProfile, output, func(recordCtx context.Context) error {
		return service.Policy.Run(recordCtx, backupProfile.Runtime, true, remote, func(runCtx context.Context) error {
			runner, err := service.NewRunner()
			if err != nil {
				return err
			}
			run, err := service.actionWorkflow(configDir, runner, backupProfile, action, false, state.Prune, output)
			if err != nil {
				return err
			}
			if err := service.recoverRepositoryLocks(runCtx, runner, backupProfile, false); err != nil {
				return err
			}
			return run(runCtx)
		})
	})
}

func (service *Service) recordRun(ctx context.Context, configDir string, backupProfile profile.Profile, action string, output io.Writer, run func(context.Context) error) error {
	recorder, err := runstatus.BeginAction(configDir, backupProfile.Name, action, service.Now())
	if err != nil {
		return err
	}
	return service.finishRecordedRun(ctx, recorder, backupProfile, output, run)
}

func (service *Service) finishRecordedRun(ctx context.Context, recorder *runstatus.Recorder, backupProfile profile.Profile, output io.Writer, run func(context.Context) error) error {
	reporter := service.NewReporter(backupProfile, output)
	_ = reporter.Report(ctx, "send-before", recorder.Status())
	status, finalErr := service.finishObservedRun(ctx, recorder, backupProfile, run)
	if status.Warning {
		_ = reporter.Report(ctx, "warning", status)
	}
	if finalErr == nil {
		_ = reporter.Report(ctx, "send-after", status)
	} else {
		_ = reporter.Report(ctx, "send-after-fail", status)
	}
	_ = reporter.Report(ctx, "send-finally", status)
	return finalErr
}

func (service *Service) finishObservedRun(ctx context.Context, recorder *runstatus.Recorder, backupProfile profile.Profile, run func(context.Context) error) (runstatus.Status, error) {
	runCtx, observation := observe(ctx)
	runErr := run(runCtx)
	outcome := observation.outcome(runErr, backupProfile.Monitoring.HistoryLimit)
	mergeRunWarning(ctx, outcome)
	finishErr := recorder.FinishOutcome(outcome, service.Now())
	status := recorder.Status()
	finalErr := errors.Join(runErr, finishErr)
	if finishErr != nil {
		status.State = "failed"
		status.ErrorCategory = "controller"
	}
	return status, finalErr
}

type scheduledExecutionKey struct{}

// WithScheduledExecution preserves scheduled host policy when invoking member workflows.
func WithScheduledExecution(ctx context.Context) context.Context {
	return context.WithValue(ctx, scheduledExecutionKey{}, true)
}

func isScheduledExecution(ctx context.Context) bool {
	scheduled, _ := ctx.Value(scheduledExecutionKey{}).(bool)
	return scheduled
}

func (service *Service) scheduleDue(state schedule.State) func(*time.Time) (bool, error) {
	return func(lastSuccess *time.Time) (bool, error) {
		if !state.CatchUp {
			return true, nil
		}
		if lastSuccess == nil {
			lastSuccess = &state.Installed
		}
		checkTime := service.Now()
		for _, expression := range state.Expressions {
			due, err := cronexpr.Due(expression, lastSuccess, checkTime)
			if err != nil || due {
				return due, err
			}
		}
		return false, nil
	}
}

// Non-dry-run targets run under the batch's profile lock and notification lifecycle.
func (service *Service) copyTarget(ctx context.Context, configDir string, runner CopyRunner, configured profile.Profile, target string, dryRun bool, output io.Writer) error {
	if dryRun {
		if err := Copy(ctx, runner, configured, target, true); err != nil {
			return err
		}
		if output != nil {
			_, err := fmt.Fprintf(output, "Would copy profile %s to target %s\n", configured.Name, target)
			return err
		}
		return nil
	}
	recorder, err := runstatus.BeginCopyTargetUnderProfileLock(configDir, configured.Name, target, service.Now())
	if err != nil {
		return err
	}
	_, err = service.finishObservedRun(ctx, recorder, configured, func(runCtx context.Context) error { return Copy(runCtx, runner, configured, target, false) })
	return err
}
