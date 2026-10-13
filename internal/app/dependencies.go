package app

import (
	"context"
	"io"
	"time"

	"resticctl/internal/hostpolicy"
	"resticctl/internal/monitoring"
	"resticctl/internal/profile"
	"resticctl/internal/restic"
	"resticctl/internal/runstatus"
)

// Runner is the base contract supplied by the process composition root.
// Workflows validate configuration-specific capabilities before execution.
type Runner = ResticRunner

// RunnerFactory creates the subprocess runner used by an application workflow.
type RunnerFactory func() (Runner, error)

type Reporter interface {
	Report(context.Context, string, runstatus.Status) error
}

type PolicyRunner interface {
	Run(context.Context, profile.Runtime, bool, bool, func(context.Context) error) error
}

type RepositoryLockRecoverer interface {
	RecoverRepositoryLocks(context.Context, restic.Config, time.Duration, bool, time.Time) error
}

// Service owns the dependencies and lifecycle of application workflows.
type Service struct {
	NewRunner   RunnerFactory
	Now         func() time.Time
	Policy      PolicyRunner
	NewReporter func(profile.Profile, io.Writer) Reporter
}

func NewService(newRunner RunnerFactory, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	service := &Service{
		NewRunner: newRunner,
		Now:       now,
		NewReporter: func(configured profile.Profile, output io.Writer) Reporter {
			return monitoring.New(configured, output)
		},
	}
	policy := hostpolicy.New()
	policy.Now = func() time.Time { return service.Now() }
	service.Policy = policy
	return service
}
