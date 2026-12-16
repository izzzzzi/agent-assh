package cli

import (
	"errors"
	"strings"

	"github.com/izzzzzi/agent-assh/internal/response"
	"github.com/spf13/cobra"
)

func NewRootCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "assh",
		Short:         "SSH workflow helper for LLM agents",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          requireKnownCommand,
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeInvalidArgs(cmd, "command required", "run assh --help")
		},
	}
	// Accepted no-op, kept for backwards compatibility: scripts written against
	// earlier versions pass --json explicitly, and operational commands always
	// emit JSON now. The contract is pinned by
	// TestDeprecatedJSONFlagRemainsAccepted — do not drop the flag without
	// deciding to break those callers.
	cmd.PersistentFlags().Bool("json", true,
		"emit JSON output (deprecated; JSON is always emitted for operational commands)")
	_ = cmd.PersistentFlags().MarkHidden("json")
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		if cmd.HasSubCommands() && cmd.Flags().NArg() > 0 {
			return requireKnownCommand(cmd, cmd.Flags().Args())
		}
		return writeInvalidArgs(cmd, err.Error(), flagErrorHint(err))
	})
	cmd.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		writeAgentHelp(cmd.Root())
	})
	cmd.AddCommand(
		newSessionListRootAlias(),
		newPromptCommand(),
		newConnectCommand(),
		newConnectInfoCommand(),
		newExecCommand(),
		newReadCommand(),
		newCapabilitiesCommand(),
		newSessionCommand(),
		newTransferCommand(),
		newForwardCommand(),
		newScanCommand(),
		newKeyDeployCommand(),
		newAuditCommand(),
		newVersionCommand(),
		newFleetExecCommand(),
	)
	setCommandHelp(cmd)
	return cmd
}

// flagErrorHint adds guidance for flags that exist elsewhere in the CLI.
// `-E`/`--password-env` is the common case: it is registered only on the
// first-login commands, so `assh exec -E …` fails with a bare "unknown
// shorthand flag" that reads like a typo. Callers then retry the same command
// instead of bootstrapping once, so the hint spells out the working path.
func flagErrorHint(err error) string {
	message := err.Error()
	if strings.Contains(message, "password-env") || strings.Contains(message, "'E' in -E") {
		return "-E/--password-env is accepted only by the first-login commands " +
			"(`assh connect`, `assh key-deploy`); `exec` and " +
			"`transfer` authenticate with `-i KEY`. Bootstrap once with " +
			"`assh connect -H HOST -u USER -E PASS_ENV -n NAME`, then run the command " +
			"against the session: `assh session exec -s SID -- \"cmd\"`"
	}
	return ""
}

func requireKnownCommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	hint := "run " + cmd.CommandPath() + " --help"
	if !cmd.HasParent() && (args[0] == "exec-async" || args[0] == "job-status" || args[0] == "job-cancel") {
		hint = "run assh session " + args[0] + " --help"
	} else if matches := cmd.SuggestionsFor(args[0]); len(matches) > 0 {
		hint = "did you mean `" + cmd.CommandPath() + " " + matches[0] + "`? " + hint
	}
	return writeInvalidArgs(cmd, "unknown command "+args[0], hint)
}

func Execute() error {
	return NewRootCommand().Execute()
}

func noPositionalArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return writeInvalidArgs(cmd, "unexpected positional arguments", "")
	}
	return nil
}

func writeInvalidArgs(cmd *cobra.Command, message, hint string) error {
	if hint == "" {
		hint = "run " + cmd.CommandPath() + " --help"
	}
	return writeError(cmd, "invalid_args", message, hint)
}

func writeJSON(cmd *cobra.Command, v any) error {
	body, err := response.Marshal(v)
	if err != nil {
		return err
	}
	_, err = cmd.OutOrStdout().Write(body)
	return err
}

func writeCommandHelp(cmd *cobra.Command, args []string) {
	if _, err := cmd.OutOrStdout().Write([]byte(cmd.UsageString())); err != nil {
		_, _ = cmd.ErrOrStderr().Write([]byte("failed to write help: " + err.Error() + "\n"))
	}
}

func setCommandHelp(cmd *cobra.Command) {
	cmd.SuggestionsMinimumDistance = 2
	for _, child := range cmd.Commands() {
		child.SetHelpFunc(writeCommandHelp)
		setCommandHelp(child)
	}
}

func writeError(cmd *cobra.Command, code, message, hint string) error {
	return writeFailure(cmd, response.Error{Error: code, Message: message, Hint: hint})
}

func writeFailure(cmd *cobra.Command, failure response.Error) error {
	body, marshalErr := response.Marshal(failure)
	if marshalErr != nil {
		return marshalErr
	}
	_, _ = cmd.ErrOrStderr().Write(body)
	return errors.New(failure.Message)
}
