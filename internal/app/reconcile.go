package app

import (
	"context"
	"errors"
	"fmt"
	"sort"

	managedaction "resticctl/internal/action"
	"resticctl/internal/group"
	"resticctl/internal/profile"
	"resticctl/internal/schedule"
)

type ScheduleChange struct {
	Group     bool
	Name      string
	Action    string
	Operation string
	DryRun    bool
	Rendered  string
}

type ScheduleReporter func(ScheduleChange) error

func reportScheduleChange(report ScheduleReporter, change ScheduleChange) error {
	if report == nil {
		return nil
	}
	return report(change)
}

func ReconcileGroupSchedules(ctx context.Context, manager schedule.Manager, configDir, executable string, configured group.Group, dryRun bool, report ScheduleReporter) error {
	if _, ok := configured.Schedules[schedule.ActionBackup]; ok {
		members, err := LoadGroupProfiles(configDir, configured)
		if err != nil {
			return err
		}
		if err := ValidateScheduledMembers(members, schedule.ActionBackup); err != nil {
			return err
		}
	}
	declared := make(map[string]struct{}, len(configured.Schedules))
	actions := make([]string, 0, len(configured.Schedules))
	for action := range configured.Schedules {
		actions = append(actions, action)
	}
	sort.Strings(actions)
	for _, action := range actions {
		item := configured.Schedules[action]
		declared[action] = struct{}{}
		spec := schedule.Spec{Name: configured.Name, TargetType: schedule.TargetGroup, Action: action, Backend: item.Backend, Executable: executable, ConfigDir: configDir, Expressions: []string{item.Cron}, CatchUp: item.CatchUp, Prune: item.Prune, Permission: schedule.PermissionUser, Enabled: true, Start: true, DryRun: dryRun}
		installed, err := schedule.LoadTargetAction(configDir, schedule.TargetGroup, configured.Name, action)
		if err == nil {
			preserveSchedulePolicy(&spec, installed)
		} else if !errors.Is(err, schedule.ErrNotInstalled) {
			return err
		}
		state, err := manager.InstallSpec(ctx, spec)
		if err != nil {
			return fmt.Errorf("cannot reconcile group %s %s schedule: %w", configured.Name, action, err)
		}
		if err := reportScheduleChange(report, ScheduleChange{Group: true, Name: configured.Name, Action: action, Operation: "install", DryRun: dryRun, Rendered: state.Rendered}); err != nil {
			return err
		}
	}
	for _, managed := range managedaction.All() {
		action := string(managed)
		if _, ok := declared[action]; ok {
			continue
		}
		if _, err := schedule.LoadTargetAction(configDir, schedule.TargetGroup, configured.Name, action); errors.Is(err, schedule.ErrNotInstalled) {
			continue
		} else if err != nil {
			return err
		}
		if !dryRun {
			if err := manager.RemoveTargetAction(ctx, configDir, schedule.TargetGroup, configured.Name, action); err != nil {
				return err
			}
		}
		if err := reportScheduleChange(report, ScheduleChange{Group: true, Name: configured.Name, Action: action, Operation: "remove", DryRun: dryRun}); err != nil {
			return err
		}
	}
	return nil
}

func ReconcileProfileSchedules(ctx context.Context, manager schedule.Manager, configDir, executable string, backupProfile profile.Profile, dryRun bool, report ScheduleReporter) error {
	if backupProfile.Schedule != nil {
		if err := ValidateScheduledMembers([]profile.Profile{backupProfile}, schedule.ActionBackup); err != nil {
			return err
		}
	}
	specs, err := declaredScheduleSpecs(configDir, executable, backupProfile, dryRun)
	if err != nil {
		return err
	}
	for _, spec := range specs {
		state, err := manager.InstallSpec(ctx, spec)
		if err != nil {
			return fmt.Errorf("cannot reconcile %s %s schedule: %w", backupProfile.Name, spec.Action, err)
		}
		if err := reportScheduleChange(report, ScheduleChange{Name: backupProfile.Name, Action: spec.Action, Operation: "install", DryRun: dryRun, Rendered: state.Rendered}); err != nil {
			return err
		}
	}
	var undeclared []string
	if backupProfile.Schedule == nil {
		undeclared = append(undeclared, schedule.ActionBackup)
	}
	if backupProfile.Forget == nil {
		undeclared = append(undeclared, schedule.ActionForget)
	}
	for _, action := range undeclared {
		if _, err := schedule.LoadAction(configDir, backupProfile.Name, action); errors.Is(err, schedule.ErrNotInstalled) {
			continue
		} else if err != nil {
			return err
		}
		if !dryRun {
			if err := manager.RemoveAction(ctx, configDir, backupProfile.Name, action); err != nil {
				return err
			}
		}
		if err := reportScheduleChange(report, ScheduleChange{Name: backupProfile.Name, Action: action, Operation: "remove", DryRun: dryRun}); err != nil {
			return err
		}
	}
	return nil
}

func declaredScheduleSpecs(configDir, executable string, backupProfile profile.Profile, dryRun bool) ([]schedule.Spec, error) {
	var specs []schedule.Spec
	if configured := backupProfile.Schedule; configured != nil {
		specs = append(specs, schedule.Spec{
			Name: backupProfile.Name, Action: schedule.ActionBackup, Backend: configured.Backend,
			Executable: executable, ConfigDir: configDir, Expressions: []string{configured.Cron},
			CatchUp: configured.CatchUp,
		})
	}
	if configured := backupProfile.Forget; configured != nil {
		specs = append(specs, schedule.Spec{
			Name: backupProfile.Name, Action: schedule.ActionForget, Backend: configured.Backend,
			Executable: executable, ConfigDir: configDir, Expressions: []string{configured.Cron},
			CatchUp: configured.CatchUp, Prune: configured.Prune,
		})
	}
	for i := range specs {
		specs[i].Permission = schedule.PermissionUser
		specs[i].Enabled = true
		specs[i].Start = true
		specs[i].DryRun = dryRun
		installed, err := schedule.LoadAction(configDir, backupProfile.Name, specs[i].Action)
		if errors.Is(err, schedule.ErrNotInstalled) {
			continue
		}
		if err != nil {
			return nil, err
		}
		preserveSchedulePolicy(&specs[i], installed)
	}
	return specs, nil
}

func preserveSchedulePolicy(spec *schedule.Spec, installed schedule.State) {
	environmentPath := installed.EnvironmentPath
	spec.EnvironmentPath = &environmentPath
	spec.Permission = installed.Permission
	spec.CronFile = installed.CronFile
	spec.User = installed.User
	spec.Priority = installed.Priority
	spec.Log = installed.Log
	spec.LockMode = installed.LockMode
	spec.LockWait = installed.LockWait
	spec.Enabled = installed.Enabled
	spec.Start = installed.Start
	spec.Network = installed.Network
	spec.ACPower = installed.ACPower
}
