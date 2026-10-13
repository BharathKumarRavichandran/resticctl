package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"resticctl/internal/app"
	"resticctl/internal/profile"
	"resticctl/internal/securefile"
)

func TestProfileCommandDispatch(t *testing.T) {
	directory := t.TempDir()
	writeCLIProfile(t, directory)
	tests := []struct {
		name      string
		arguments []string
		want      []string
	}{
		{name: "init", arguments: []string{"init", "example"}, want: []string{"init"}},
		{
			name:      "snapshots",
			arguments: []string{"snapshots", "example"},
			want:      []string{"snapshots", "--tag", "profile:example"},
		},
		{name: "check", arguments: []string{"check", "example"}, want: []string{"check"}},
		{
			name:      "stats",
			arguments: []string{"stats", "example", "--mode", "raw-data"},
			want:      []string{"stats", "--tag", "profile:example", "--mode", "raw-data"},
		},
		{
			name:      "ls",
			arguments: []string{"ls", "example", "latest", "/documents", "--long", "--recursive"},
			want:      []string{"ls", "--tag", "profile:example", "--long", "--recursive", "--", "latest", "/documents"},
		},
		{
			name:      "find",
			arguments: []string{"find", "example", "*.json", "*.yaml", "--ignore-case"},
			want:      []string{"find", "--tag", "profile:example", "--ignore-case", "--", "*.json", "*.yaml"},
		},
		{
			name:      "diff",
			arguments: []string{"diff", "example", "abc123", "def456", "--metadata"},
			want:      []string{"diff", "--metadata", "--", "abc123", "def456"},
		},
		{
			name:      "dump",
			arguments: []string{"dump", "example", "latest", "/documents", "--archive", "zip", "--target", "backup.zip"},
			want:      []string{"dump", "--tag", "profile:example", "--archive", "zip", "--target", "backup.zip", "--", "latest", "/documents"},
		},
		{name: "key list", arguments: []string{"key", "list", "example"}, want: []string{"key", "list"}},
		{name: "key add", arguments: []string{"key", "add", "example"}, want: []string{"key", "add"}},
		{
			name:      "key remove",
			arguments: []string{"key", "remove", "example", "abc123"},
			want:      []string{"key", "remove", "abc123"},
		},
		{
			name:      "backup flags",
			arguments: []string{"backup", "example", "--dry-run"},
			want: []string{
				"backup", "--group-by", "host,tags", "--tag", "profile:example", "--dry-run", "--json", "--", profile.Dir(directory),
			},
		},
		{
			name:      "forget flags",
			arguments: []string{"forget", "example", "--prune", "--dry-run"},
			want: []string{
				"forget", "--tag", "profile:example", "--group-by", "host,tags", "--keep-last", "2", "--prune", "--dry-run",
			},
		},
		{
			name:      "restore flags",
			arguments: []string{"restore", "example", "latest", "target", "--dry-run"},
			want: []string{
				"restore", "--tag", "profile:example", "--target", "target", "--dry-run", "--verbose=2", "--", "latest",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runner := &recordingRunner{}
			cli := newTestCommandLine(io.Discard, io.Discard)
			cli.service.NewRunner = func() (app.Runner, error) { return runner, nil }
			arguments := append(append([]string(nil), test.arguments...), "--config-dir", directory)

			status, err := cli.run(context.Background(), arguments)
			if err != nil || status != 0 {
				t.Fatalf("status=%d error=%v", status, err)
			}
			if len(runner.runs) != 1 {
				t.Fatalf("runs = %d, want 1", len(runner.runs))
			}
			if got := runner.runs[0].arguments; !slices.Equal(got, test.want) {
				t.Fatalf("arguments = %v, want %v", got, test.want)
			}
		})
	}
}

func TestKeyRemoveRejectsForceFlag(t *testing.T) {
	directory := t.TempDir()
	writeCLIProfile(t, directory)
	runner := &recordingRunner{}
	cli := newTestCommandLine(io.Discard, io.Discard)
	cli.service.NewRunner = func() (app.Runner, error) { return runner, nil }

	status, err := cli.run(context.Background(), []string{
		"key", "remove", "example", "--force", "--config-dir", directory,
	})
	if status != 2 || err == nil {
		t.Fatalf("status=%d error=%v, want usage error", status, err)
	}
	if len(runner.runs) != 0 {
		t.Fatalf("runs = %d, want 0", len(runner.runs))
	}
}

func TestKeyRemoveRejectsInvalidKeyID(t *testing.T) {
	directory := t.TempDir()
	writeCLIProfile(t, directory)
	runner := &recordingRunner{}
	cli := newTestCommandLine(io.Discard, io.Discard)
	cli.service.NewRunner = func() (app.Runner, error) { return runner, nil }

	status, err := cli.run(context.Background(), []string{
		"key", "remove", "example", "--config-dir", directory, "--", "not-a-key",
	})
	if status != 2 || err == nil || !strings.Contains(err.Error(), "invalid key ID") {
		t.Fatalf("status=%d error=%v, want invalid key ID error", status, err)
	}
	if len(runner.runs) != 0 {
		t.Fatalf("runs = %d, want 0", len(runner.runs))
	}
}

func TestRunPassesResticFlagsWithoutParsingThem(t *testing.T) {
	directory := t.TempDir()
	writeCLIProfile(t, directory)
	runner := &recordingRunner{}
	cli := newTestCommandLine(io.Discard, io.Discard)
	cli.service.NewRunner = func() (app.Runner, error) { return runner, nil }

	status, err := cli.run(context.Background(), []string{
		"--config-dir", directory, "run", "example", "mount", "--help",
	})
	if status != 0 || err != nil {
		t.Fatalf("status=%d error=%v", status, err)
	}
	want := []string{"mount", "--help"}
	if len(runner.runs) != 1 || !slices.Equal(runner.runs[0].arguments, want) {
		t.Fatalf("runs = %#v, want arguments %v", runner.runs, want)
	}
}

func TestRunOnlyConsumesLeadingResticctlFlags(t *testing.T) {
	cli := newTestCommandLine(io.Discard, io.Discard)
	arguments := []string{"example", "find", "--config-dir", "literal-pattern"}
	got, err := cli.extractRunConfigDir(arguments)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, arguments) || cli.configDir != "" {
		t.Fatalf("arguments = %v, config dir = %q", got, cli.configDir)
	}
}

func TestExecutionErrorHasRuntimeStatus(t *testing.T) {
	directory := t.TempDir()
	writeCLIProfile(t, directory)
	wantErr := errors.New("runner unavailable")
	cli := newTestCommandLine(io.Discard, io.Discard)
	cli.service.NewRunner = func() (app.Runner, error) { return nil, wantErr }

	status, err := cli.run(
		context.Background(),
		[]string{"snapshots", "example", "--config-dir", directory},
	)
	if status != 1 {
		t.Fatalf("status = %d, want 1", status)
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
}

func TestExecutionErrorDoesNotPrintUsage(t *testing.T) {
	directory := t.TempDir()
	writeCLIProfile(t, directory)
	var stderr strings.Builder
	cli := newTestCommandLine(io.Discard, &stderr)
	cli.service.NewRunner = func() (app.Runner, error) { return nil, errors.New("runner unavailable") }

	status, err := cli.run(context.Background(), []string{"backup", "example", "--config-dir", directory})
	if status != 1 || err == nil {
		t.Fatalf("status=%d error=%v", status, err)
	}
	if strings.Contains(stderr.String(), "Usage:") {
		t.Fatalf("runtime failure printed usage:\n%s", stderr.String())
	}
}

func writeCLIProfile(t *testing.T, directory string) {
	t.Helper()
	directory = profile.Dir(directory)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	files := []struct {
		name  string
		value any
	}{
		{
			name: "example.json",
			value: profile.Profile{
				Repository:  "test-repository",
				PrivateFile: "example.credentials.json",
				BackupPaths: []string{"."},
				ForgetArgs:  []string{"--keep-last", "2"},
			},
		},
		{
			name: "example.credentials.json",
			value: map[string]any{"credentials": profile.RepositoryCredentials{
				Environment: map[string]string{},
				Password:    profile.PasswordSource{Command: []string{"unused"}},
			}},
		},
	}
	for _, file := range files {
		content, err := json.Marshal(file.value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, file.name), content, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := securefile.Protect(filepath.Join(directory, file.name)); err != nil {
			t.Fatal(err)
		}
	}
}
