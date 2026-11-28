package cli

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"resticctl/internal/app"
	"resticctl/internal/restic"
)

type exitingRunner struct {
	recordingRunner
	code int
}

func (runner *exitingRunner) Run(ctx context.Context, config restic.Config, arguments []string, cwd string) error {
	_ = runner.recordingRunner.Run(ctx, config, arguments, cwd)
	return &restic.ExitError{Code: runner.code}
}

func TestResticExitCodeBecomesProcessStatus(t *testing.T) {
	directory := t.TempDir()
	writeCLIProfile(t, directory)
	for _, code := range []int{3, 10, 12} {
		cli := newTestCommandLine(io.Discard, io.Discard)
		cli.service.NewRunner = func() (app.Runner, error) { return &exitingRunner{code: code}, nil }
		status, err := cli.run(context.Background(), []string{"--config-dir", directory, "snapshots", "example"})
		if err == nil || status != code {
			t.Errorf("restic exit %d: status=%d err=%v, want status %d", code, status, err, code)
		}
	}
}

func TestUnknownNestedSubcommandIsUsageError(t *testing.T) {
	for _, arguments := range [][]string{
		{"group", "bakup", "nightly"},
		{"schedule", "instal", "home"},
		{"key", "remov", "home", "abc"},
		{"profile", "renme", "a", "b"},
	} {
		var stdout, stderr bytes.Buffer
		status, err := runForTest(context.Background(), arguments, &stdout, &stderr)
		if status != 2 || err == nil || !strings.Contains(stderr.String(), "Usage:") {
			t.Errorf("%v: status=%d err=%v; want usage error", arguments, status, err)
		}
	}
}

func TestRunHelpShowsHelp(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		var stdout, stderr bytes.Buffer
		status, err := runForTest(context.Background(), []string{"run", flag}, &stdout, &stderr)
		if status != 0 || err != nil || !strings.Contains(stdout.String(), "Repository and password flags are managed by resticctl") {
			t.Errorf("run %s: status=%d err=%v stdout=%q", flag, status, err, stdout.String())
		}
	}
}

func TestRunRejectsSecondaryRepositoryFlags(t *testing.T) {
	directory := t.TempDir()
	writeCLIProfile(t, directory)
	for _, argument := range []string{"--repo2=/attacker", "--repository-file2=/tmp/r", "--password-file2=/tmp/p", "--password-command2=sh -c id"} {
		runner := &recordingRunner{}
		cli := newTestCommandLine(io.Discard, io.Discard)
		cli.service.NewRunner = func() (app.Runner, error) { return runner, nil }
		status, err := cli.run(context.Background(), []string{"--config-dir", directory, "run", "example", "copy", argument})
		if err == nil || status == 0 {
			t.Errorf("%s accepted: status=%d runs=%v", argument, status, runner.runs)
			continue
		}
		for _, run := range runner.runs {
			if slices.Contains(run.arguments, argument) {
				t.Errorf("%s reached restic: %v", argument, run.arguments)
			}
		}
	}
}

func TestBareRootPrintsUsageOnce(t *testing.T) {
	var stdout, stderr bytes.Buffer
	status, _ := runForTest(context.Background(), nil, &stdout, &stderr)
	if status != 2 {
		t.Fatalf("status=%d", status)
	}
	if strings.Contains(stdout.String(), "Usage:") && strings.Contains(stderr.String(), "Usage:") {
		t.Fatalf("usage printed on both streams:\nstdout=%q\nstderr=%q", stdout.String(), stderr.String())
	}
}
