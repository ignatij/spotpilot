// Package commands registers and wires all Cobra commands for spotpilot.
package commands

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ignatij/spotpilot/internal/config"
	"github.com/ignatij/spotpilot/internal/output"
)

// BuildInfo holds version metadata.
type BuildInfo struct {
	Version   string
	Commit    string
	BuildDate string
}

// rootFlags holds the parsed global flags.
type rootFlags struct {
	plain      bool
	configPath string
	verbose    bool
	debug      bool
}

type cmdError struct {
	command string
	err     error
}

func (e *cmdError) Error() string { return e.err.Error() }
func (e *cmdError) Unwrap() error { return e.err }

func cmdErr(command string, err error) error {
	if err == nil {
		return nil
	}
	return &cmdError{command: command, err: err}
}

// Execute builds the root command, runs it with args, renders structured error
// envelopes when execution or CLI parsing fails, and returns the process exit code.
func Execute(info BuildInfo, args []string, stdout, stderr io.Writer) int {
	root, flags := newRootWithFlags(info)
	root.SetArgs(args)
	return executeRoot(root, flags, args, stdout, stderr)
}

func executeRoot(root *cobra.Command, flags *rootFlags, args []string, stdout, stderr io.Writer) int {
	root.SetOut(stdout)
	root.SetErr(stderr)

	cmd, err := root.ExecuteC()
	if err == nil {
		return 0
	}

	commandName := root.Name()
	var finalErr error

	var ce *cmdError
	if errors.As(err, &ce) {
		commandName = ce.command
		finalErr = ce.err
	} else {
		// Errors returned directly by Cobra (unknown command, unknown flag,
		// invalid argument count) are CLI validation failures.
		if cmd != nil && cmd != root {
			commandName = strings.TrimPrefix(cmd.CommandPath(), root.Name()+" ")
		}
		finalErr = &output.AppError{
			Cat: output.CategoryValidation,
			Err: err,
		}
	}

	plain := flags.plain || hasPlainFlag(args)
	r := output.NewRenderer(stdout, plain)
	env := output.ErrorEnvelope(commandName, finalErr)
	if renderErr := r.Render(env); renderErr != nil {
		_, _ = fmt.Fprintf(stderr, "render error: %v\n", renderErr)
	}
	return output.ExitCode(finalErr)
}

func hasPlainFlag(args []string) bool {
	plain := false
	for _, arg := range args {
		if arg == "--" {
			break
		}
		switch arg {
		case "--plain", "--plain=true":
			plain = true
		case "--plain=false":
			plain = false
		}
	}
	return plain
}

// NewRoot builds and returns the root Cobra command with all subcommands registered.
func NewRoot(info BuildInfo) *cobra.Command {
	root, _ := newRootWithFlags(info)
	return root
}

func newRootWithFlags(info BuildInfo) (*cobra.Command, *rootFlags) {
	var flags rootFlags

	root := &cobra.Command{
		Use:           "spotpilot",
		Short:         "Control Spotify from the command line — built for AI agents",
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.PersistentFlags().BoolVar(&flags.plain, "plain", false, "output a single human-readable line instead of JSON")
	root.PersistentFlags().StringVar(&flags.configPath, "config", "", "path to config file (default: $XDG_CONFIG_HOME/spotpilot/config.yaml)")
	root.PersistentFlags().BoolVar(&flags.verbose, "verbose", false, "enable verbose output")
	root.PersistentFlags().BoolVar(&flags.debug, "debug", false, "enable debug output")

	// cfgFor returns a resolved Config for use in subcommands.
	cfgFor := func() (config.Config, error) {
		cfg, err := config.Load(flags.configPath)
		if err != nil {
			return cfg, &output.AppError{
				Cat:     output.CategoryValidation,
				Message: "invalid configuration",
				Err:     err,
			}
		}
		cfg.Plain = flags.plain
		cfg.Verbose = flags.verbose
		cfg.Debug = flags.debug
		return cfg, nil
	}

	root.AddCommand(newVersionCmd(info, &flags))
	root.AddCommand(newLoginCmd(&flags, cfgFor))
	root.AddCommand(newPlayCmd(&flags, cfgFor))
	root.AddCommand(newPauseCmd(&flags, cfgFor))
	root.AddCommand(newResumeCmd(&flags, cfgFor))
	root.AddCommand(newNextCmd(&flags, cfgFor))
	root.AddCommand(newPreviousCmd(&flags, cfgFor))
	root.AddCommand(newStatusCmd(&flags, cfgFor))
	root.AddCommand(newPlaylistCmd(&flags, cfgFor))
	root.AddCommand(newCodexCmd(&flags))
	root.AddCommand(newCopilotCmd(&flags))
	root.AddCommand(newGeminiCmd(&flags))

	return root, &flags
}

// renderer builds an output.Renderer from the command's configured output writer and global flags.
func renderer(cmd *cobra.Command, flags *rootFlags) *output.Renderer {
	return output.NewRenderer(cmd.OutOrStdout(), flags.plain)
}
