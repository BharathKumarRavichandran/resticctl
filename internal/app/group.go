package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	managedaction "resticctl/internal/action"
	"resticctl/internal/group"
	"resticctl/internal/profile"
	"resticctl/internal/runstatus"
	"resticctl/internal/schedule"
)

// GroupProgress describes presentation events emitted by sequential execution.
type GroupProgress struct {
	Phase    string
	Group    string
	Profile  string
	Action   string
	Index    int
	Total    int
	Failures int
	Err      error
}

type GroupReporter func(GroupProgress) error

func LoadGroupProfiles(configDir string, configured group.Group) ([]profile.Profile, error) {
	profiles := make([]profile.Profile, 0, len(configured.Profiles))
	for _, member := range configured.Profiles {
		configuredProfile, err := profile.Load(profile.Dir(configDir), member)
		if err != nil {
			return nil, fmt.Errorf("invalid profile %s in group %s: %w", member, configured.Name, err)
		}
		profiles = append(profiles, configuredProfile)
	}
	return profiles, nil
}

func loadGroup(configDir, name string) (group.Group, []profile.Profile, error) {
	configured, err := group.Load(configDir, name)
	if err != nil {
		return group.Group{}, nil, err
	}
	profiles, err := LoadGroupProfiles(configDir, configured)
	return configured, profiles, err
}

func ValidateScheduledMembers(members []profile.Profile, action string) error {
	if action != schedule.ActionBackup {
		return nil
	}
	for _, member := range members {
		if err := profile.ValidateScheduledBackup(member); err != nil {
			return fmt.Errorf("profile %s: %w", member.Name, err)
		}
		if err := ValidateDatabaseTools(member); err != nil {
			return fmt.Errorf("profile %s: %w", member.Name, err)
		}
	}
	return nil
}

func (service *Service) RunGroup(ctx context.Context, configDir, name, action string, dryRun, prune bool, output io.Writer, report GroupReporter) error {
	if err := validateActionOptions(action, dryRun, prune); err != nil {
		return err
	}
	configured, members, err := loadGroup(configDir, name)
	if err != nil {
		return err
	}
	if err := validateGroupAction(members, action); err != nil {
		return err
	}
	if action == schedule.ActionBackup {
		for _, member := range members {
			if err := ValidateDatabaseTools(member); err != nil {
				return fmt.Errorf("profile %s: %w", member.Name, err)
			}
		}
	}
	configuredDryRun := false
	for _, member := range members {
		memberDryRun := member.CommandDryRun(action)
		if err := validateActionOptions(action, dryRun || memberDryRun, prune); err != nil {
			return fmt.Errorf("profile %s: %w", member.Name, err)
		}
		configuredDryRun = configuredDryRun || memberDryRun
	}
	var recorder *runstatus.Recorder
	if !dryRun && !configuredDryRun {
		recorder, err = runstatus.BeginGroupAction(configDir, name, action, service.Now())
		if err != nil {
			return err
		}
	}
	return service.runGroup(ctx, configDir, configured, members, action, dryRun, prune, output, report, recorder)
}

func (service *Service) ScheduledGroup(ctx context.Context, manager schedule.Manager, configDir, name, action string, output io.Writer) (bool, error) {
	configured, members, err := loadGroup(configDir, name)
	if err != nil {
		return false, err
	}
	state, err := schedule.LoadTargetAction(configDir, schedule.TargetGroup, name, action)
	if err != nil {
		return false, err
	}
	if err := manager.Verify(ctx, state); err != nil {
		return false, err
	}
	if err := validateGroupAction(members, action); err != nil {
		return false, err
	}
	if err := ValidateScheduledMembers(members, action); err != nil {
		return false, err
	}
	for _, member := range members {
		if member.CommandDryRun(action) {
			return false, fmt.Errorf("scheduled %s cannot use a configured Restic dry-run option in profile %s", action, member.Name)
		}
	}
	wait, err := scheduleLockWait(state)
	if err != nil {
		return false, err
	}
	recorder, due, err := runstatus.BeginGroupActionIf(ctx, configDir, name, action, wait, service.Now, service.scheduleDue(state))
	if err != nil || !due {
		return due, err
	}
	return true, service.runGroup(WithScheduledExecution(ctx), configDir, configured, members, action, false, state.Prune, output, nil, recorder)
}

func validateGroupAction(members []profile.Profile, action string) error {
	if !managedaction.Action(action).Capabilities().Recordable {
		return fmt.Errorf("unsupported group action %q", action)
	}
	for _, member := range members {
		if action == schedule.ActionCopy && len(member.Copies) == 0 {
			return fmt.Errorf("profile %s has no copy targets", member.Name)
		}
	}
	return nil
}

func (service *Service) runGroup(ctx context.Context, configDir string, configured group.Group, members []profile.Profile, action string, dryRun, prune bool, output io.Writer, report GroupReporter, recorder *runstatus.Recorder) error {
	runCtx, observation := observe(ctx)
	runErr := service.runGroupMembers(runCtx, configDir, configured, members, action, dryRun, prune, output, report)
	if recorder != nil {
		runErr = errors.Join(runErr, recorder.FinishOutcome(observation.outcome(runErr, 100), service.Now()))
	}
	if runErr != nil || report == nil {
		return runErr
	}
	return report(GroupProgress{Phase: "group-after", Group: configured.Name, Action: action, Index: len(members), Total: len(members)})
}

func (service *Service) runGroupMembers(ctx context.Context, configDir string, configured group.Group, members []profile.Profile, action string, dryRun, prune bool, output io.Writer, report GroupReporter) error {
	emit := func(phase string, index int, name string, failures int, err error) error {
		if report == nil {
			return nil
		}
		return report(GroupProgress{Phase: phase, Group: configured.Name, Profile: name, Action: action, Index: index, Total: len(members), Failures: failures, Err: err})
	}
	var failures []error
	for index, member := range members {
		if err := emit("before", index+1, member.Name, len(failures), nil); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		err := service.RunAction(ctx, configDir, member, action, dryRun, prune, output)
		if err == nil {
			if err := emit("after", index+1, member.Name, len(failures), nil); err != nil {
				return errors.Join(errors.Join(failures...), err)
			}
			continue
		}
		failures = append(failures, fmt.Errorf("profile %s: %w", member.Name, err))
		if outputErr := emit("failed", index+1, member.Name, len(failures), err); outputErr != nil {
			return errors.Join(errors.Join(failures...), outputErr)
		}
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || !configured.ContinueOnError {
			return errors.Join(errors.Join(failures...), emit("stopped", index+1, member.Name, len(failures), err))
		}
	}
	if len(failures) != 0 {
		return errors.Join(errors.Join(failures...), emit("group-failed", len(members), "", len(failures), nil))
	}
	return nil
}

func scheduleLockWait(state schedule.State) (time.Duration, error) {
	if state.LockMode != schedule.LockWait {
		return 0, nil
	}
	return time.ParseDuration(state.LockWait)
}
