package cli

import (
	"strconv"

	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/spf13/cobra"
)

func newSessionWatchCommand() *cobra.Command {
	var sid string

	cmd := &cobra.Command{
		Use:           "watch",
		Short:         "Print the command to watch the session",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noPositionalArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}

			entry, err := session.LoadRegistry(stateBaseDir(), sid)
			if err != nil {
				return writeError(cmd, "session_not_found", err.Error(), "")
			}

			attach := watchSSHCommand(entry)
			return writeJSON(cmd, map[string]any{
				"ok":          true,
				"sid":         sid,
				"session":     entry.Label,
				"host":        entry.Host,
				"user":        entry.User,
				"tmux_name":   entry.TmuxName,
				"attach_cmd":  attach,
				"watch_cmd":   attach,
				"description": "Run the attach_cmd in a separate terminal to watch the agent's tmux session in real-time.",
			})
		},
	}

	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session id")
	return cmd
}

// watchSSHCommand builds the manual ssh attach command for a session,
// carrying the non-default port, identity file and jump host the session
// was opened with — without them the pasted command cannot reach the host.
func watchSSHCommand(entry session.RegistryEntry) string {
	command := "ssh"
	if entry.Port != 0 && entry.Port != 22 {
		command += " -p " + strconv.Itoa(entry.Port)
	}
	if entry.Identity != "" {
		command += " -i " + remote.SingleQuote(entry.Identity)
	}
	if entry.Jump != "" {
		command += " -J " + remote.SingleQuote(entry.Jump)
	}
	return command + " " + entry.User + "@" + entry.Host + " -t 'tmux attach -t " + entry.TmuxName + "'"
}
