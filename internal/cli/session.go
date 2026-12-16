package cli

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/izzzzzi/agent-assh/internal/ids"
	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/response"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/izzzzzi/agent-assh/internal/transport"
	"github.com/spf13/cobra"
)

func newSessionCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "session",
		Args:          requireKnownCommand,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeInvalidArgs(cmd, "session subcommand required", "run assh session --help")
		},
	}

	cmd.AddCommand(
		newSessionOpenCommand(),
		newSessionExecCommand(),
		newSessionExecAsyncCommand(),
		newSessionJobStatusCommand(),
		newSessionJobCancelCommand(),
		newSessionReadCommand(),
		newSessionCloseCommand(),
		newSessionListCommand(),
		newSessionDiscoverCommand(),
		newSessionExportCommand(),
		newSessionGCCommand(),
		newSessionProcessListCommand(),
		newSessionProcessKillCommand(),
		newSessionServiceCommand(),
		newSessionWatchCommand(),
	)
	return cmd
}

func newSessionOpenCommand() *cobra.Command {
	ssh := defaultSSHOptions()
	var label string
	var installTmux bool
	var ttl time.Duration

	cmd := &cobra.Command{
		Use:           "open",
		Short:         "Open a persistent shell with existing credentials",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return writeInvalidArgs(cmd, "unexpected positional arguments", "")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSessionOpen(cmd, ssh, label, installTmux, ttl)
		},
	}

	bindSSHOptions(cmd, &ssh, standardSSHOptionFlags())
	cmd.Flags().StringVarP(&label, "name", "n", "", "session label")
	cmd.Flags().BoolVar(&installTmux, "install-tmux", false, "install tmux if missing")
	cmd.Flags().DurationVar(&ttl, "ttl", 12*time.Hour, "session ttl")
	return cmd
}

func runSessionOpen(cmd *cobra.Command, ssh sshOptions, label string, installTmux bool, ttl time.Duration) error {
	if err := ssh.validate(true); err != nil {
		return writeInvalidArgs(cmd, err.Error(), "")
	}
	if ttl < time.Second {
		return writeInvalidArgs(cmd, "ttl must be at least one second", "")
	}

	sid, err := ids.New()
	if err != nil {
		return writeError(cmd, "internal_error", err.Error(), "")
	}
	metadata := session.NewMetadata(sid, label, ttl, clientID())
	entry := session.RegistryEntry{Host: ssh.Host, User: ssh.User, Port: ssh.Port, Identity: ssh.Identity,
		Jump: ssh.Jump, HostKeyPolicy: ssh.HostKeyPolicy, ForcePTY: ssh.ForcePTY}
	remoteCommand, err := session.PrepareOpen(stateBaseDir(), metadata, &entry)
	if err != nil {
		return writeError(cmd, "internal_error", err.Error(), "")
	}
	if installTmux {
		remoteCommand = "command -v tmux >/dev/null 2>&1 || " + session.InstallTmuxRemoteCommand() + "; " + remoteCommand
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration(ssh.TimeoutSecond)*time.Second)
	defer cancel()
	result := runSSH(ctx, ssh.command(), remoteCommand)
	if code := lifecycleResultErrorCode(ctx.Err(), result); code != "" {
		if code == "tmux_missing" || code == "tmux_install_failed" || code == "auth_failed" || code == "host_key_failed" {
			if err := session.DeleteRegistry(stateBaseDir(), sid); err != nil {
				return writeError(cmd, "internal_error", err.Error(), session.RecoveryHint(sid))
			}
			return writeError(cmd, code, sshResultErrorMessage(ctx.Err(), result), "")
		}
		return writeError(cmd, code, sshResultErrorMessage(ctx.Err(), result), session.RecoveryHint(sid))
	}

	entry.Opening = false
	if err := session.SaveRegistry(stateBaseDir(), entry); err != nil {
		return writeError(cmd, "internal_error", err.Error(), session.RecoveryHint(sid))
	}
	writeAudit("session_open", sid, ssh.Host, ssh.User, remoteCommand, result.ExitCode,
		countLines(result.Stdout), countLines(result.Stderr))

	return writeJSON(cmd, response.OK{
		"ok":           true,
		"install_tmux": installTmux,
		"session":      label,
		"sid":          sid,
		"tmux_name":    metadata.TmuxName,
		"host":         ssh.Host,
		"user":         ssh.User,
	})
}

func clientID() string {
	return firstNonEmpty(os.Getenv("ASSH_CLIENT_ID"), os.Getenv("CODEX_THREAD_ID"))
}

func newSessionCloseCommand() *cobra.Command {
	var sid string
	ssh := defaultSSHOptions()
	cmd := &cobra.Command{
		Use:           "close -s SID",
		Short:         "Close a session and remove its remote files",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return writeInvalidArgs(cmd, "unexpected positional arguments", "")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}
			entry, err := session.LoadRegistry(stateBaseDir(), sid)
			if errors.Is(err, os.ErrNotExist) {
				return writeJSON(cmd, response.OK{"ok": true, "sid": sid, "status": "not_registered", "closed": false})
			}
			if err != nil {
				return writeError(cmd, "session_not_found", err.Error(), "")
			}
			remoteCommand, err := session.CloseRemoteCommand(entry.SID, entry.TmuxName)
			if err != nil {
				return writeInvalidArgs(cmd, err.Error(), "")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 300*time.Second)
			defer cancel()
			result := runSSH(ctx, sessionSSHFromEntry(entry, ssh, 300), remoteCommand)
			if code := lifecycleResultErrorCode(ctx.Err(), result); code != "" {
				writeAudit("session_close_failed", sid, entry.Host, entry.User, remoteCommand, result.ExitCode, 0, 0)
				return writeError(cmd, code, sshResultErrorMessage(ctx.Err(), result), "")
			}
			if err := session.ArchiveRegistry(stateBaseDir(), sid); err != nil {
				return writeError(cmd, "internal_error", err.Error(), "")
			}
			writeAudit("session_close", entry.SID, entry.Host, entry.User, remoteCommand,
				result.ExitCode, countLines(result.Stdout), countLines(result.Stderr))
			return writeJSON(cmd, response.OK{"ok": true, "sid": sid, "session": entry.Label, "closed": true})
		},
	}
	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session id")
	bindSSHOptions(cmd, &ssh, sshOptionFlags{jump: true})
	return cmd
}

func newSessionGCCommand() *cobra.Command {
	var execute bool
	var host string
	var olderThan time.Duration
	var sid string
	cmd := &cobra.Command{
		Use:           "gc",
		Short:         "Clean up stale sessions",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return writeInvalidArgs(cmd, "unexpected positional arguments", "")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if sid != "" && !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "invalid --sid", "")
			}
			if cmd.Flags().Changed("older-than") && olderThan < time.Second {
				return writeInvalidArgs(cmd, "--older-than must be at least one second", "")
			}
			entries, err := session.ListRegistry(stateBaseDir())
			if err != nil {
				return writeError(cmd, "internal_error", err.Error(), "")
			}
			candidates := make([]string, 0)
			deleted := make([]string, 0)
			cleanupErrors := make([]map[string]string, 0)
			now := time.Now().UTC()
			for _, entry := range entries {
				if !gcCandidate(entry, sid, host, olderThan, now) {
					continue
				}
				candidates = append(candidates, entry.SID)
				if !execute {
					continue
				}

				idle := olderThan
				if idle == 0 {
					idle = time.Duration(entry.TTLSeconds) * time.Second
				}
				remoteCommand, err := session.GCRemoteCommand(entry.SID, entry.TmuxName, idle)
				if err != nil {
					cleanupErrors = append(cleanupErrors, map[string]string{"sid": entry.SID, "error": err.Error()})
					continue
				}
				ctx, cancel := context.WithTimeout(cmd.Context(), 300*time.Second)
				result := runSSH(ctx, sessionSSHFromEntry(entry, sshOptions{Batch: true}, 300), remoteCommand)
				code := lifecycleResultErrorCode(ctx.Err(), result)
				cancel()
				if code != "" {
					writeAudit("session_gc_failed", entry.SID, entry.Host, entry.User, remoteCommand, result.ExitCode, 0, 0)
					cleanupErrors = append(cleanupErrors, map[string]string{"sid": entry.SID, "error": code})
					continue
				}
				if err := session.ArchiveRegistry(stateBaseDir(), entry.SID); err != nil {
					cleanupErrors = append(cleanupErrors, map[string]string{"sid": entry.SID, "error": err.Error()})
					continue
				}
				deleted = append(deleted, entry.SID)
				writeAudit("session_gc", entry.SID, entry.Host, entry.User, remoteCommand,
					result.ExitCode, countLines(result.Stdout), countLines(result.Stderr))
			}
			return writeJSON(cmd, response.OK{
				"ok":         true,
				"dry_run":    !execute,
				"candidates": candidates,
				"deleted":    deleted,
				"errors":     cleanupErrors,
			})
		},
	}
	cmd.Flags().StringVarP(&sid, "sid", "s", "", "restrict cleanup to one registered session")
	cmd.Flags().BoolVar(&execute, "execute", false, "delete remote sessions and local registry entries")
	cmd.Flags().StringVar(&host, "host", "", "filter by host")
	cmd.Flags().DurationVar(&olderThan, "older-than", 0, "include sessions older than duration")
	return cmd
}

func sessionSSHFromEntry(entry session.RegistryEntry, override sshOptions, timeout int) transport.SSHCommand {
	opts := sshOptionsFromEntry(entry)
	opts.Jump = firstNonEmpty(override.Jump, entry.Jump)
	opts.Batch = override.Batch
	opts.TimeoutSecond = timeout
	return opts.command()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func markerInt(text string, marker string, fallback int) int {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, marker+"=") {
			value, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, marker+"=")))
			if err == nil {
				return value
			}
		}
	}
	return fallback
}

// registeredSessionLifecycleError maps SSH-level failures of a registered
// session (auth, connection, tmux missing, output gone) to
// session_unreachable/session_stale errors with a reconnect hint, so agents
// stop retrying dead SIDs and re-bootstrap with explicit auth instead.
func registeredSessionLifecycleError(cmd *cobra.Command, entry session.RegistryEntry,
	code string, message string) error {
	if code == "" {
		return nil
	}
	hint := reconnectHint(entry)
	switch code {
	case "auth_failed", "connection_error", "host_key_failed", "timeout", "ssh_missing":
		return writeError(cmd, "session_unreachable", "registered session could not be reached over SSH: "+message, hint)
	case "tmux_missing":
		return writeError(cmd, "session_stale",
			"registered session host is reachable but tmux is unavailable: "+message, hint)
	default:
		lower := strings.ToLower(message)
		if strings.Contains(lower, "session_not_found") || strings.Contains(lower, "tmux_send_failed") {
			return writeError(cmd, "session_stale", "registered remote tmux session is gone: "+message, hint)
		}
		return writeError(cmd, code, message, "")
	}
}

func reconnectHint(entry session.RegistryEntry) string {
	name := entry.Label
	if name == "" {
		name = entry.SID
	}
	host := entry.Host
	user := entry.User
	if host == "" {
		host = "HOST"
	}
	if user == "" {
		user = "USER"
	}
	key := "KEY"
	if entry.Identity != "" {
		key = entry.Identity
	}
	return "do not keep retrying this SID; reconnect with explicit auth: " +
		"assh connect -H " + host + " -u " + user + " -i " + key + " -n " + name + " or " +
		"assh connect -H " + host + " -u " + user + " -E PASSWORD_ENV -n " + name + "; " +
		"prefer assh connect --ssh-config ALIAS -n " + name + " for repeat use"
}

// outputNotFoundHint explains a missing seq without sending the caller into a
// reconnect. A wrong --seq is the usual cause and the session is still alive, so
// the reconnect advice would abandon a healthy session. Every attempt consumes a
// seq number even when it fails (see session_exec), which makes gaps normal —
// `assh session list` reports the current value for the SID.
func outputNotFoundHint(entry session.RegistryEntry, seq int) string {
	sid := entry.SID
	if sid == "" {
		sid = "SID"
	}
	return "the session is still registered; seq " + strconv.Itoa(seq) +
		" has no stored output (numbers are consumed even when a command fails, so gaps are normal); " +
		"run `assh session list` to read the current seq for " + sid +
		", then `assh session read -s " + sid + " --seq N --limit 50`"
}

func gcCandidate(e session.RegistryEntry, sid, host string, olderThan time.Duration, now time.Time) bool {
	if sid != "" && sid != e.SID || host != "" && host != e.Host {
		return false
	}
	if olderThan == 0 {
		return e.Expired(now)
	}
	return !e.IdleSince().After(now.Add(-olderThan))
}
