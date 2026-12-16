package cli

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/response"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/spf13/cobra"
)

func newSessionListCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List local sessions",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noPositionalArgs,
		RunE:          runSessionList,
	}

	return cmd
}

// newSessionListRootAlias exposes `assh ls` and `assh list` at the top level.
// Sessions are the thing callers look for most often, and transcripts show
// agents reaching for `assh ls` rather than `assh session list`. It is hidden
// because it is discoverability, not a second command.
func newSessionListRootAlias() *cobra.Command {
	cmd := newSessionListCommand()
	cmd.Use = "ls"
	cmd.Aliases = []string{"list"}
	cmd.Hidden = true
	cmd.Short = "List local sessions (alias for `assh session list`)"
	return cmd
}

func runSessionList(cmd *cobra.Command, args []string) error {
	entries, err := session.ListRegistry(stateBaseDir())
	if err != nil {
		return writeError(cmd, "internal_error", err.Error(), "")
	}

	now := time.Now().UTC()
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].CreatedAt.Equal(entries[j].CreatedAt) {
			return entries[i].CreatedAt.After(entries[j].CreatedAt)
		}
		return entries[i].SID < entries[j].SID
	})

	sessions := make([]response.OK, 0, len(entries))
	for _, entry := range entries {
		expired := entry.Expired(now)
		sessions = append(sessions, response.OK{
			"sid":          entry.SID,
			"session":      entry.Label,
			"host":         entry.Host,
			"user":         entry.User,
			"port":         entry.Port,
			"created_at":   entry.CreatedAt,
			"ttl_seconds":  entry.TTLSeconds,
			"seq":          entry.Seq,
			"tmux_name":    entry.TmuxName,
			"opening":      entry.Opening,
			"last_used":    entry.IdleSince(),
			"owned":        entry.ClientID != "" && entry.ClientID == clientID(),
			"expired":      expired,
			"status_basis": "ttl_only",
			"reachable":    "unknown",
		})
	}

	return writeJSON(cmd, response.OK{
		"ok":       true,
		"count":    len(sessions),
		"sessions": sessions,
	})
}

// Discover is read-only. A matching name alone never authorizes deletion.
func newSessionDiscoverCommand() *cobra.Command {
	var sid string
	cmd := &cobra.Command{
		Use:   "discover -s SID",
		Short: "Find remote sessions",
		Args:  noPositionalArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}
			entry, err := session.LoadRegistry(stateBaseDir(), sid)
			if err != nil {
				return writeError(cmd, "session_not_found", err.Error(), "")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			c := sessionSSHFromEntry(entry, sshOptions{Batch: true}, 30)
			result := runSSH(ctx, c, session.DiscoverRemoteCommand())
			if code := lifecycleResultErrorCode(ctx.Err(), result); code != "" {
				return writeError(cmd, code, sshResultErrorMessage(ctx.Err(), result), "")
			}
			found := []response.OK{}
			for _, line := range strings.Split(string(result.Stdout), "\n") {
				fields := strings.Fields(line)
				if len(fields) != 4 || !strings.HasPrefix(fields[0], "assh_") {
					continue
				}
				id := strings.TrimPrefix(fields[0], "assh_")
				if !remote.SafeSID(id) {
					continue
				}
				e, err := session.LoadRegistry(stateBaseDir(), id)
				known := err == nil && e.Host == entry.Host && e.User == entry.User && e.Port == entry.Port && e.Jump == entry.Jump
				found = append(found, response.OK{"sid": id, "registered": known, "attached": fields[1],
					"windows": fields[2], "activity": fields[3]})
			}
			return writeJSON(cmd, response.OK{"ok": true, "sessions": found})
		}}
	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session providing the SSH target")
	return cmd
}
