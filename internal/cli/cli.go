package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"resticctl/internal/app"
	"resticctl/internal/group"
	"resticctl/internal/profile"
	"resticctl/internal/restic"
	"resticctl/internal/schedule"
)

// Dependencies contains process-level services supplied by the executable.
type Dependencies struct {
	NewRunner          func() (app.Runner, error)
	NewScheduleManager func() schedule.Manager
	Executable         func() (string, error)
	Now                func() time.Time
	Version            string
}

type commandLine struct {
	configDir          string
	stdout             io.Writer
	stderr             io.Writer
	service            *app.Service
	newScheduleManager func() schedule.Manager
	executable         func() (string, error)
	version            string
}

type profileAction func(context.Context, app.ResticRunner, profile.Profile) error

// Run executes the command line and returns its process status.
func Run(ctx context.Context, arguments []string, stdout, stderr io.Writer, dependencies Dependencies) (int, error) {
	return newCommandLine(stdout, stderr, dependencies).run(ctx, arguments)
}

func newCommandLine(stdout, stderr io.Writer, dependencies Dependencies) *commandLine {
	return &commandLine{
		stdout:             stdout,
		stderr:             stderr,
		service:            app.NewService(dependencies.NewRunner, dependencies.Now),
		newScheduleManager: dependencies.NewScheduleManager,
		executable:         dependencies.Executable,
		version:            dependencies.Version,
	}
}

func (cli *commandLine) run(ctx context.Context, arguments []string) (int, error) {
	root := cli.rootCommand()
	root.SetArgs(arguments)
	if err := root.ExecuteContext(ctx); err != nil {
		var executionErr *executionError
		if errors.As(err, &executionErr) {
			var exitErr *restic.ExitError
			if errors.As(executionErr.cause, &exitErr) && exitErr.Code > 0 && exitErr.Code < 256 {
				return exitErr.Code, executionErr.cause
			}
			return 1, executionErr.cause
		}
		if usageErr := cli.writeUsage(root, arguments); usageErr != nil {
			return 2, errors.Join(err, usageErr)
		}
		return 2, err
	}
	return 0, nil
}

func (cli *commandLine) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "resticctl",
		Short:         "Manage profile-based restic backups",
		Version:       cli.version,
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.NoArgs,
	}
	root.SetOut(cli.stdout)
	root.SetErr(cli.stderr)
	root.SetVersionTemplate("resticctl {{.Version}}\n")
	root.PersistentFlags().StringVar(
		&cli.configDir,
		"config-dir",
		"",
		"configuration directory (default: platform config directory)",
	)
	root.AddCommand(
		cli.profileManageCommand(),
		cli.createCommand(),
		cli.listCommand(),
		cli.showCommand(),
		cli.groupCommand(),
		cli.initCommand(),
		cli.backupCommand(),
		cli.copyCommand(),
		cli.migrateCommand(),
		cli.validateCommand(),
		cli.snapshotsCommand(),
		cli.statsCommand(),
		cli.lsCommand(),
		cli.findCommand(),
		cli.diffCommand(),
		cli.dumpCommand(),
		cli.keyCommand(),
		cli.checkCommand(),
		cli.runCommand(),
		cli.forgetCommand(),
		cli.restoreCommand(),
		cli.statusCommand(),
		cli.scheduleCommand(),
	)
	requireSubcommands(root)
	return root
}

// A command group without RunE is not runnable, so cobra would print help,
// skip its Args check, and exit 0 for a mistyped subcommand.
func requireSubcommands(command *cobra.Command) {
	if command.HasSubCommands() && command.RunE == nil && command.Run == nil {
		command.RunE = func(*cobra.Command, []string) error { return errors.New("command is required") }
	}
	for _, child := range command.Commands() {
		requireSubcommands(child)
	}
}

func (cli *commandLine) executeForProfile(ctx context.Context, name string, action profileAction) error {
	configDir, err := cli.resolveConfigDir()
	if err != nil {
		return err
	}
	backupProfile, err := profile.Load(profile.Dir(configDir), name)
	if err != nil {
		return err
	}
	runner, err := cli.service.NewRunner()
	if err != nil {
		return err
	}
	return action(ctx, runner, backupProfile)
}

func (cli *commandLine) completeProfiles(
	_ *cobra.Command,
	arguments []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	if len(arguments) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	configDir, err := cli.resolveConfigDir()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, err := profile.List(profile.Dir(configDir))
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	matching := make([]string, 0, len(names))
	for _, name := range names {
		if strings.HasPrefix(name, toComplete) {
			matching = append(matching, name)
		}
	}
	return matching, cobra.ShellCompDirectiveNoFileComp
}

func (cli *commandLine) completeGroups(
	_ *cobra.Command,
	arguments []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	if len(arguments) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	configDir, err := cli.resolveConfigDir()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, err := group.List(configDir)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	matching := make([]string, 0, len(names))
	for _, name := range names {
		if strings.HasPrefix(name, toComplete) {
			matching = append(matching, name)
		}
	}
	return matching, cobra.ShellCompDirectiveNoFileComp
}

func (cli *commandLine) completeRestoreArguments(
	command *cobra.Command,
	arguments []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	switch len(arguments) {
	case 0:
		return cli.completeProfiles(command, arguments, toComplete)
	case 2:
		return nil, cobra.ShellCompDirectiveFilterDirs
	default:
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
}

func (cli *commandLine) completeFirstProfile(
	command *cobra.Command,
	arguments []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	if len(arguments) == 0 {
		return cli.completeProfiles(command, arguments, toComplete)
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

func (cli *commandLine) resolveConfigDir() (string, error) {
	if cli.configDir != "" {
		return cli.configDir, nil
	}
	return profile.DefaultDir()
}

type executionError struct{ cause error }

func (err *executionError) Error() string { return err.cause.Error() }
func (err *executionError) Unwrap() error { return err.cause }

func execute(action func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, arguments []string) error {
		if err := action(command, arguments); err != nil {
			return &executionError{cause: err}
		}
		return nil
	}
}

func (cli *commandLine) writeUsage(root *cobra.Command, arguments []string) error {
	command, _, err := root.Find(arguments)
	if err != nil || command == nil {
		command = root
	}
	return writeOutput(cli.stderr, "%s", command.UsageString())
}

func writeOutput(writer io.Writer, format string, arguments ...any) error {
	if _, err := fmt.Fprintf(writer, format, arguments...); err != nil {
		return fmt.Errorf("cannot write command output: %w", err)
	}
	return nil
}
