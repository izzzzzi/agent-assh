package cli

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/izzzzzi/agent-assh/internal/ids"
	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/response"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/spf13/cobra"
)

func newSessionExecAsyncCommand() *cobra.Command {
	var sid string
	var timeout int
	ssh := defaultSSHOptions()

	cmd := &cobra.Command{
		Use:           "exec-async -s SID [flags] -- 'command'",
		Short:         "Start a background job and return job_id",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}
			if len(args) == 0 {
				return writeInvalidArgs(cmd, "command required", "")
			}
			if timeout < 1 {
				timeout = 3600
			}

			entry, err := session.LoadRegistry(stateBaseDir(), sid)
			if err != nil {
				return writeError(cmd, "session_not_found", err.Error(), "")
			}

			userCommand := remoteCommand(args)

			if result, handled, errReturn := classifyCommand(cmd, userCommand); handled {
				return errReturn
			} else if result.Dangerous {
				return writeError(cmd, "dangerous_command_requires_confirmation",
					"command looks destructive; exec-async does not support --confirm-danger for safety reasons",
					result.Message)
			}
			if err := rejectByProfile(cmd, entry.Profile, userCommand); err != nil {
				return err
			}

			jobID, err := ids.New()
			if err != nil {
				return writeError(cmd, "internal_error", err.Error(), "")
			}
			if err := session.Touch(stateBaseDir(), entry.SID); err != nil {
				return writeError(cmd, "internal_error", err.Error(), "")
			}
			jobName := "assh_job_" + jobID

			// The launch is a detached tmux new-window, so 30s is ample; the job
			// timeout itself is enforced remotely inside the tmux window.
			remoteCommand := execAsyncRemoteCommand(sid, entry.TmuxName, jobName, userCommand, timeout)
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()

			statusCmd := "assh session job-status -s " + sid + " --job-id " + jobID
			result := runSSH(ctx, sessionSSHFromEntry(entry, ssh, 30), remoteCommand)
			if code := lifecycleResultErrorCode(ctx.Err(), result); code != "" {
				if code == "timeout" {
					return writeFailure(cmd, response.Error{
						Error: code, Message: sshResultErrorMessage(ctx.Err(), result), SID: sid, JobID: jobID,
						Hint: "launch unconfirmed. Do not relaunch. Check `" + statusCmd + "`",
					})
				}
				return registeredSessionLifecycleError(cmd, entry, code, sshResultErrorMessage(ctx.Err(), result))
			}

			// No seq is consumed: job files live outside the numbered seq space.
			writeAudit("session_exec_async", sid, entry.Host, entry.User, userCommand, 0, 0, 0)
			return writeJSON(cmd, map[string]any{
				"ok":         true,
				"sid":        sid,
				"job_id":     jobID,
				"job_name":   jobName,
				"session":    entry.Label,
				"status_cmd": statusCmd,
				"cancel_cmd": "assh session job-cancel -s " + sid + " --job-id " + jobID,
			})
		},
	}

	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session id")
	cmd.Flags().IntVarP(&timeout, "timeout", "t", 3600, "timeout in seconds")
	bindSSHOptions(cmd, &ssh, sshOptionFlags{jump: true})
	return cmd
}

func newSessionJobStatusCommand() *cobra.Command {
	var sid string
	var jobID string
	var lines int
	var raw bool
	var noRedact bool
	ssh := defaultSSHOptions()

	cmd := &cobra.Command{
		Use:           "job-status -s SID --job-id JOB",
		Short:         "Check a job and read its latest output",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noPositionalArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}
			if jobID == "" {
				return writeInvalidArgs(cmd, "--job-id is required", "")
			}
			// jobID flows into a remote `mkdir -p .../<jobName>` path and a
			// tmux window name with NO shell quoting. Reject anything that
			// is not a valid assh id, otherwise a caller-supplied value like
			// "x; <cmd>" executes arbitrary commands on the remote host.
			if !ids.Valid(jobID) {
				return writeInvalidArgs(cmd, "--job-id must be a valid assh job id (hex, 8-32 chars)", "")
			}
			if lines < 1 {
				lines = 50
			}

			entry, err := session.LoadRegistry(stateBaseDir(), sid)
			if err != nil {
				return writeError(cmd, "session_not_found", err.Error(), "")
			}

			if err := session.Touch(stateBaseDir(), entry.SID); err != nil {
				return writeError(cmd, "internal_error", err.Error(), "")
			}
			jobName := "assh_job_" + jobID
			remoteCommand := jobStatusRemoteCommand(sid, jobName, lines)
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			result := runSSH(ctx, sessionSSHFromEntry(entry, ssh, 30), remoteCommand)
			if code := lifecycleResultErrorCode(ctx.Err(), result); code != "" {
				return writeError(cmd, code, sshResultErrorMessage(ctx.Err(), result), "")
			}

			job := parseJobState(result.Stdout)
			if job.status == "unknown" {
				return writeError(cmd, "job_status_unknown", "missing or invalid job state", "check the job before retrying")
			}
			output, redactionCount := applyReadRedaction(job.output, noRedact)
			if raw {
				_, _ = cmd.OutOrStdout().Write([]byte(output))
				return nil
			}

			payload := map[string]any{
				"ok":              true,
				"sid":             sid,
				"job_id":          jobID,
				"status":          job.status,
				"alive":           job.status == "running",
				"completed":       job.status == "completed",
				"output":          output,
				"redacted":        redactionCount > 0,
				"redaction_count": redactionCount,
			}
			if job.status == "completed" {
				payload["rc"] = job.rc
			}
			return writeJSON(cmd, payload)
		},
	}

	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session id")
	cmd.Flags().StringVar(&jobID, "job-id", "", "job id")
	cmd.Flags().IntVarP(&lines, "lines", "n", 50, "output lines to return")
	cmd.Flags().BoolVar(&raw, "raw", false, "print only content without JSON")
	cmd.Flags().BoolVar(&noRedact, "no-redact", false, "disable best-effort secret redaction in served output")
	bindSSHOptions(cmd, &ssh, sshOptionFlags{jump: true})
	return cmd
}

func newSessionJobCancelCommand() *cobra.Command {
	var sid string
	var jobID string
	ssh := defaultSSHOptions()

	cmd := &cobra.Command{
		Use:           "job-cancel -s SID --job-id JOB",
		Short:         "Cancel a background job",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noPositionalArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}
			if jobID == "" {
				return writeInvalidArgs(cmd, "--job-id is required", "")
			}
			// See job-status: jobID is used unquoted in remote paths and
			// tmux targets; reject non-assh-id values to prevent command
			// injection via --job-id.
			if !ids.Valid(jobID) {
				return writeInvalidArgs(cmd, "--job-id must be a valid assh job id (hex, 8-32 chars)", "")
			}

			entry, err := session.LoadRegistry(stateBaseDir(), sid)
			if err != nil {
				return writeError(cmd, "session_not_found", err.Error(), "")
			}

			remoteCommand := jobCancelRemoteCommand(sid, entry.TmuxName, "assh_job_"+jobID)
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			result := runSSH(ctx, sessionSSHFromEntry(entry, ssh, 30), remoteCommand)
			if code := lifecycleResultErrorCode(ctx.Err(), result); code != "" {
				return writeError(cmd, code, sshResultErrorMessage(ctx.Err(), result), "")
			}

			job := parseJobState(result.Stdout)
			if job.status == "unknown" {
				return writeError(cmd, "job_status_unknown", "missing or invalid job state", "check the job before retrying")
			}
			if job.status == "not_found" {
				return writeError(cmd, "job_not_found", "no such job in session "+sid,
					"use the job_id returned by `assh session exec-async`")
			}
			return writeJSON(cmd, map[string]any{
				"ok":     true,
				"sid":    sid,
				"job_id": jobID,
				"status": job.status,
			})
		},
	}

	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session id")
	cmd.Flags().StringVar(&jobID, "job-id", "", "job id")
	bindSSHOptions(cmd, &ssh, sshOptionFlags{jump: true})
	return cmd
}

// jobDir keeps a job's files inside its session directory, so closing or
// collecting the session removes them along with everything else.
func jobDir(sid, jobName string) string {
	return "~/.assh/sessions/" + sid + "/jobs/" + jobName
}

const jobStateMarker = "__ASSH_JOB_STATE__="

// execAsyncRemoteCommand builds the remote launch command for a job. The user
// command goes into cmd.sh; a small run.sh wrapper picks bash when available.
// The tmux window runner caps execution with `timeout` when the remote host
// has it (GNU coreutils); without it the job runs uncapped, matching the
// pre-timeout behavior. A non-positive timeout disables the cap entirely —
// `timeout 0` would already mean that to GNU timeout, but staying explicit
// keeps the generated command readable.
func execAsyncRemoteCommand(sid, tmuxName, jobName, command string, timeout int) string {
	dir := jobDir(sid, jobName)
	outFile := dir + "/output.log"
	rcFile := dir + "/rc"
	scriptFile := dir + "/cmd.sh"
	runFile := dir + "/run.sh"
	runner := "if command -v bash >/dev/null 2>&1; then bash " + scriptFile + "; else sh " + scriptFile + "; fi"
	launcher := "if command -v timeout >/dev/null 2>&1; then timeout " + strconv.Itoa(timeout) +
		" sh " + runFile + "; else sh " + runFile + "; fi"
	if timeout <= 0 {
		launcher = "sh " + runFile
	}
	return strings.Join([]string{
		"umask 077", "mkdir -p " + dir + "/",
		"printf '%s\\n' " + remote.SingleQuote(command) + " > " + scriptFile,
		"printf '%s\\n' " + remote.SingleQuote(runner) + " > " + runFile,
		"tmux new-window -d -t " + remote.SingleQuote(tmuxName) + " -n " + remote.SingleQuote(jobName) +
			" sh -c '" + launcher + " > " + outFile + " 2>&1; echo $? > " + rcFile + "'",
	}, " && ")
}

// jobStateSnippet prints the job state as the last line of stdout. A cancelled
// marker wins over rc: the killed runner may still get to write its exit status.
func jobStateSnippet(dir string) string {
	return "if test -f " + dir + "/cancelled; then s=cancelled; " +
		"elif test -s " + dir + "/rc; then s=\"rc:$(cat " + dir + "/rc)\"; else s=running; fi; " +
		"printf '\\n" + jobStateMarker + "%s\\n' \"$s\""
}

func jobStatusRemoteCommand(sid, jobName string, lines int) string {
	dir := jobDir(sid, jobName)
	return "test -f " + dir + "/cmd.sh || { echo " + jobStateMarker + "not_found; exit 0; }; " +
		"tail -n " + strconv.Itoa(lines) + " " + dir + "/output.log 2>/dev/null; " +
		jobStateSnippet(dir)
}

func jobCancelRemoteCommand(sid, tmuxName, jobName string) string {
	dir := jobDir(sid, jobName)
	return "test -f " + dir + "/cmd.sh || { echo " + jobStateMarker + "not_found; exit 0; }; " +
		"test -s " + dir + "/rc || test -f " + dir + "/cancelled || { tmux kill-window -t " +
		remote.SingleQuote("="+tmuxName+":="+jobName) +
		" || exit 4; : > " + dir + "/cancelled || exit 4; }; " +
		jobStateSnippet(dir)
}

type jobState struct {
	status string // running | completed | cancelled | not_found
	rc     int
	output string
}

// parseJobState splits job-status stdout into the job output and the state
// line appended by jobStateSnippet.
func parseJobState(stdout []byte) jobState {
	text := string(stdout)
	idx := strings.LastIndex(text, jobStateMarker)
	if idx < 0 {
		return jobState{status: "unknown"}
	}
	state := strings.TrimSpace(text[idx+len(jobStateMarker):])
	job := jobState{status: state, output: strings.TrimSuffix(text[:idx], "\n")}
	if value, ok := strings.CutPrefix(state, "rc:"); ok {
		job.status = "completed"
		rc, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || rc < 0 || rc > 255 {
			return jobState{status: "unknown"}
		}
		job.rc = rc
	} else if state != "running" && state != "cancelled" && state != "not_found" {
		return jobState{status: "unknown"}
	}
	return job
}
