package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/safety"
	"github.com/izzzzzi/agent-assh/internal/transport"
	"github.com/spf13/cobra"
)

func newTransferSyncCommand() *cobra.Command {
	ssh := defaultSSHOptions()
	var direction string
	var source string
	var dest string
	var deleteFlag bool
	var excludes []string
	var sid string

	cmd := &cobra.Command{
		Use:           "sync",
		Short:         "Synchronize a directory using push or pull",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noPositionalArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := applySessionTarget(cmd, &ssh, sid); err != nil {
				return err
			}
			return runTransferSync(cmd, ssh, direction, source, dest, deleteFlag, excludes)
		},
	}

	bindSSHOptions(cmd, &ssh, standardSSHOptionFlags())
	cmd.Flags().StringVarP(&sid, "sid", "s", "", "use connection settings from a registered session")
	cmd.Flags().StringVar(&direction, "direction", "push", "sync direction: push or pull")
	cmd.Flags().StringVar(&source, "source", "", "source path")
	cmd.Flags().StringVar(&dest, "dest", "", "destination path")
	cmd.Flags().BoolVar(&deleteFlag, "delete", false, "delete extraneous files at destination")
	cmd.Flags().StringArrayVar(&excludes, "exclude", nil, "exclude pattern (repeatable)")
	return cmd
}

// runTransferSync runs the rsync transfer once the flags and the optional
// --sid retargeting have been applied to the ssh options.
func runTransferSync(cmd *cobra.Command, ssh sshOptions, direction, source, dest string,
	deleteFlag bool, excludes []string) error {
	if err := ssh.validate(true); err != nil {
		return writeInvalidArgs(cmd, err.Error(), "")
	}
	if source == "" || dest == "" {
		return writeInvalidArgs(cmd, "--source and --dest are required", "")
	}
	if direction != "push" && direction != "pull" {
		return writeInvalidArgs(cmd, "--direction must be push or pull", "")
	}
	if err := validateSyncDeleteTarget(cmd, direction, deleteFlag, dest); err != nil {
		return err
	}

	// No --info=progress2: rsync < 3.1.0 (still common on remote hosts)
	// rejects it with "unrecognized option", and the progress stream is
	// noise in captured output anyway.
	rsyncArgs := []string{"-az"}
	if deleteFlag {
		rsyncArgs = append(rsyncArgs, "--delete")
	}
	for _, ex := range excludes {
		rsyncArgs = append(rsyncArgs, "--exclude="+ex)
	}

	// SSH options for rsync.
	sshTarget := ssh.User + "@" + ssh.Host
	rsyncArgs = append(rsyncArgs, "-e", rsyncSSHCommand(ssh))

	operands, err := rsyncOperands(direction, source, dest, sshTarget)
	if err != nil {
		return writeInvalidArgs(cmd, err.Error(),
			"rename the path, or use `assh transfer put`/`get`, which do not go through a remote shell")
	}
	rsyncArgs = append(rsyncArgs, operands...)

	ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration(ssh.TimeoutSecond)*time.Second)
	defer cancel()

	execCmd := exec.CommandContext(ctx, "rsync", rsyncArgs...)
	output, err := execCmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return writeError(cmd, "timeout", "rsync timed out", "")
		}
		return writeError(cmd, "sync_failed", firstNonEmpty(strings.TrimSpace(string(output)), err.Error()), "")
	}

	writeAudit("transfer_sync", "", ssh.Host, ssh.User, "rsync "+direction, 0, countLines(output), 0)

	return writeJSON(cmd, map[string]any{
		"ok":        true,
		"host":      ssh.Host,
		"user":      ssh.User,
		"direction": direction,
		"source":    source,
		"dest":      dest,
		"delete":    deleteFlag,
	})
}

func validateSyncDeleteTarget(cmd *cobra.Command, direction string, deleteFlag bool, dest string) error {
	if !deleteFlag || direction != "push" {
		return nil
	}
	if r := safety.CheckSyncDeleteTarget(dest); r.Dangerous {
		return writeError(cmd, "dangerous_command_requires_confirmation",
			"transfer sync --delete refuses critical system path ("+r.Rule+")",
			"remove --delete or target a non-system directory")
	}
	return nil
}

// rsyncOperands returns the `-- SRC DST` tail of the rsync command line.
func rsyncOperands(direction, source, dest, sshTarget string) ([]string, error) {
	remotePath := dest
	if direction == "pull" {
		remotePath = source
	}
	// rsync hands the remote path to the remote shell, and whether it escapes
	// it depends on the rsync version on both ends.
	if strings.ContainsAny(remotePath, "$`;|&<>()'\"\\\n\r") {
		return nil, errors.New("remote path contains shell metacharacters")
	}
	// `--` ends option parsing: a local path starting with `-` must not be
	// read as an rsync option (e.g. --rsh=...).
	if direction == "push" {
		return []string{"--", source, sshTarget + ":" + dest}, nil
	}
	return []string{"--", sshTarget + ":" + source, dest}, nil
}

func rsyncSSHCommand(ssh sshOptions) string {
	args := []string{"ssh", "-T"}
	if ssh.Port != 0 && ssh.Port != 22 {
		args = append(args, "-p", fmt.Sprintf("%d", ssh.Port))
	}
	if ssh.Identity != "" {
		args = append(args, "-i", ssh.Identity)
	}
	if ssh.Jump != "" {
		args = append(args, "-J", ssh.Jump)
	}
	if ssh.Batch {
		args = append(args, "-o", "BatchMode=yes")
	}
	if value := transport.StrictHostKeyChecking(ssh.HostKeyPolicy); value != "" {
		args = append(args, "-o", "StrictHostKeyChecking="+value)
	}
	return shellJoin(args)
}

func shellJoin(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, shellQuoteIfNeeded(arg))
	}
	return strings.Join(quoted, " ")
}

func shellQuoteIfNeeded(arg string) string {
	if arg == "" || strings.ContainsAny(arg, " \t\n'\"\\;$&|<>`()[]{}!*?") {
		return remote.SingleQuote(arg)
	}
	return arg
}
