package app

import (
	"context"
	"errors"
	"sync"

	"resticctl/internal/profile"
	"resticctl/internal/restic"
	"resticctl/internal/runstatus"
)

type runObservation struct {
	mu           sync.Mutex
	warning      bool
	warningState bool
	statistics   *runstatus.Statistics
	exitCode     *int
}

type observationKey struct{}

func observe(ctx context.Context) (context.Context, *runObservation) {
	observation := &runObservation{}
	return context.WithValue(ctx, observationKey{}, observation), observation
}

func invokeRestic(ctx context.Context, runner ResticRunner, backupProfile profile.Profile, arguments []string, cwd string) error {
	var err error
	if backupProfile.Monitoring.BackupStatistics && len(arguments) > 0 && arguments[0] == "backup" {
		if capable, ok := runner.(ResultRunner); ok {
			jsonArguments := arguments
			if !hasOption(arguments, "--json") {
				jsonArguments = insertOption(arguments, "--json")
			}
			result, runErr := capable.RunWithResult(ctx, resticConfig(backupProfile), jsonArguments, cwd)
			err = runErr
			recordBackupSummary(ctx, result)
		} else {
			err = errors.New("runner does not support backup statistics")
		}
	} else {
		err = runner.Run(ctx, resticConfig(backupProfile), arguments, cwd)
	}
	return applyResticExitPolicy(ctx, backupProfile, err)
}

func recordBackupSummary(ctx context.Context, result restic.Result) {
	if result.Summary == nil {
		return
	}
	if observation, ok := ctx.Value(observationKey{}).(*runObservation); ok {
		summary := result.Summary
		observation.mu.Lock()
		observation.statistics = &runstatus.Statistics{
			FilesNew:            summary.FilesNew,
			FilesChanged:        summary.FilesChanged,
			FilesUnmodified:     summary.FilesUnmodified,
			DirsNew:             summary.DirsNew,
			DirsChanged:         summary.DirsChanged,
			DirsUnmodified:      summary.DirsUnmodified,
			DataBlobs:           summary.DataBlobs,
			TreeBlobs:           summary.TreeBlobs,
			DataAddedBytes:      summary.DataAddedBytes,
			TotalFilesProcessed: summary.TotalFilesProcessed,
			TotalBytesProcessed: summary.TotalBytesProcessed,
		}
		observation.mu.Unlock()
	}
}

func applyResticExitPolicy(ctx context.Context, backupProfile profile.Profile, err error) error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		remaining := make([]error, len(causes))
		for i, cause := range causes {
			remaining[i] = applyResticExitPolicy(ctx, backupProfile, cause)
		}
		return errors.Join(remaining...)
	}
	var exitError *restic.ExitError
	if !errors.As(err, &exitError) || exitError.Code != 3 {
		return err
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		if applyResticExitPolicy(ctx, backupProfile, wrapped.Unwrap()) != nil {
			return err
		}
		return nil
	}
	recordResticWarning(ctx, backupProfile, exitError.Code)
	if backupProfile.Monitoring.WarningPolicy == "warning" || backupProfile.Monitoring.WarningPolicy == "success" {
		return nil
	}
	return err
}

func recordResticWarning(ctx context.Context, backupProfile profile.Profile, code int) {
	if observation, ok := ctx.Value(observationKey{}).(*runObservation); ok {
		observation.mu.Lock()
		observation.warning = true
		observation.warningState = backupProfile.Monitoring.WarningPolicy == "warning"
		observation.exitCode = &code
		observation.mu.Unlock()
	}
}

func hasOption(arguments []string, target string) bool {
	for _, argument := range arguments {
		if argument == "--" {
			return false
		}
		if argument == target {
			return true
		}
	}
	return false
}

func insertOption(arguments []string, option string) []string {
	result := append([]string(nil), arguments...)
	for index, argument := range result {
		if argument == "--" {
			return append(result[:index], append([]string{option}, result[index:]...)...)
		}
	}
	return append(result, option)
}

func (observation *runObservation) outcome(err error, historyLimit int) runstatus.Outcome {
	observation.mu.Lock()
	defer observation.mu.Unlock()
	return runstatus.Outcome{Err: err, ExitCode: observation.exitCode, Warning: observation.warning, WarningState: observation.warningState, Statistics: observation.statistics, HistoryLimit: historyLimit}
}

func mergeRunWarning(ctx context.Context, outcome runstatus.Outcome) {
	if !outcome.Warning {
		return
	}
	if observation, ok := ctx.Value(observationKey{}).(*runObservation); ok {
		observation.mu.Lock()
		observation.warning = true
		observation.warningState = observation.warningState || outcome.WarningState
		observation.exitCode = outcome.ExitCode
		observation.mu.Unlock()
	}
}
