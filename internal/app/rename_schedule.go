package app

import (
	"context"
	"errors"
	"fmt"

	managedaction "resticctl/internal/action"
	"resticctl/internal/runstatus"
	"resticctl/internal/schedule"
)

func RenameProfileWithSchedules(ctx context.Context, manager schedule.Manager, configDir, oldName, newName string, dryRun bool, executable func() (string, error)) ([]string, error) {
	var installed []schedule.State
	for _, managed := range managedaction.All() {
		action := string(managed)
		if _, err := schedule.LoadAction(configDir, newName, action); err == nil {
			return nil, fmt.Errorf("refusing to overwrite existing %s schedule for profile %s", action, newName)
		} else if !errors.Is(err, schedule.ErrNotInstalled) {
			return nil, err
		}
		state, err := schedule.LoadAction(configDir, oldName, action)
		if err == nil {
			if state.Executable == "" {
				state.Executable, err = executable()
				if err != nil {
					return nil, fmt.Errorf("cannot find resticctl executable for legacy %s schedule: %w", action, err)
				}
			}
			installed = append(installed, state)
		} else if !errors.Is(err, schedule.ErrNotInstalled) {
			return nil, err
		}
	}
	changes, err := RenameProfile(ctx, configDir, oldName, newName, true)
	if err != nil {
		return nil, err
	}
	for _, state := range installed {
		changes = append(changes, "reinstall "+state.Action+" schedule for "+newName)
	}
	if dryRun {
		return changes, nil
	}
	first, second := oldName, newName
	if second < first {
		first, second = second, first
	}
	lockErr := runstatus.WithProfileLock(ctx, configDir, first, func() error {
		return runstatus.WithProfileLock(ctx, configDir, second, func() error {
			return applyProfileRename(ctx, manager, configDir, oldName, newName, installed)
		})
	})
	return changes, lockErr
}

func applyProfileRename(ctx context.Context, manager schedule.Manager, configDir, oldName, newName string, installed []schedule.State) error {
	if len(installed) == 0 {
		_, err := RenameProfileUnderLocks(ctx, configDir, oldName, newName)
		return err
	}
	removed := make([]schedule.State, 0, len(installed))
	for _, state := range installed {
		if err := manager.RemoveAction(ctx, configDir, oldName, state.Action); err != nil {
			var rollbackErr error
			for _, previous := range removed {
				_, restoreErr := manager.InstallSpec(context.WithoutCancel(ctx), renameScheduleSpec(configDir, oldName, previous))
				rollbackErr = errors.Join(rollbackErr, restoreErr)
			}
			return errors.Join(fmt.Errorf("cannot remove old %s schedule: %w", state.Action, err), rollbackErr)
		}
		removed = append(removed, state)
	}
	if _, err := RenameProfileUnderLocks(ctx, configDir, oldName, newName); err != nil {
		var rollbackErr error
		for _, state := range installed {
			_, restoreErr := manager.InstallSpec(context.WithoutCancel(ctx), renameScheduleSpec(configDir, oldName, state))
			rollbackErr = errors.Join(rollbackErr, restoreErr)
		}
		return errors.Join(err, rollbackErr)
	}
	installedNew := make([]schedule.State, 0, len(installed))
	for _, state := range installed {
		spec := renameScheduleSpec(configDir, newName, state)
		newState, err := manager.InstallSpec(ctx, spec)
		if err != nil {
			rollbackCtx := context.WithoutCancel(ctx)
			var rollbackErr error
			for _, applied := range installedNew {
				rollbackErr = errors.Join(rollbackErr, manager.RemoveAction(rollbackCtx, configDir, newName, applied.Action))
			}
			_, rollbackRenameErr := RenameProfileUnderLocks(rollbackCtx, configDir, newName, oldName)
			rollbackErr = errors.Join(rollbackErr, rollbackRenameErr)
			for _, previous := range installed {
				_, restoreErr := manager.InstallSpec(rollbackCtx, renameScheduleSpec(configDir, oldName, previous))
				rollbackErr = errors.Join(rollbackErr, restoreErr)
			}
			return errors.Join(fmt.Errorf("cannot install new %s schedule: %w", state.Action, err), rollbackErr)
		}
		installedNew = append(installedNew, newState)
	}
	return nil
}

func renameScheduleSpec(configDir, name string, state schedule.State) schedule.Spec {
	expressions := state.Expressions
	if len(expressions) == 0 {
		expressions = []string{state.Expression}
	}
	environmentPath := state.EnvironmentPath
	return schedule.Spec{
		Name: name, TargetType: schedule.TargetProfile, Action: state.Action, Expressions: expressions,
		Backend: state.Backend, Executable: state.Executable, ConfigDir: configDir, CatchUp: state.CatchUp,
		Prune: state.Prune, Permission: state.Permission, CronFile: state.CronFile, User: state.User,
		Priority: state.Priority, Log: RenamedMonitoringPath(configDir, state.Profile, name, state.Log), LockMode: state.LockMode, LockWait: state.LockWait,
		Enabled: state.Enabled, Start: state.Start, Network: state.Network, ACPower: state.ACPower,
		EnvironmentPath: &environmentPath,
	}
}
