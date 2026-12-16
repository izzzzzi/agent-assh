package cli

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/izzzzzi/agent-assh/internal/remote"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/spf13/cobra"
)

func newSessionProcessListCommand() *cobra.Command {
	var sid string
	var filter string
	var top int
	ssh := defaultSSHOptions()

	cmd := &cobra.Command{
		Use:           "ps",
		Short:         "List remote processes",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noPositionalArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}
			if top < 1 {
				top = 20
			}

			entry, err := session.LoadRegistry(stateBaseDir(), sid)
			if err != nil {
				return writeError(cmd, "session_not_found", err.Error(), "")
			}

			remoteCommand := remoteProcessListCommand(filter, top)
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			result := runSSH(ctx, sessionSSHFromEntry(entry, ssh, 30), remoteCommand)
			if code := sshResultErrorCode(ctx.Err(), result); code != "" {
				return writeError(cmd, code, sshResultErrorMessage(ctx.Err(), result), "")
			}

			if strings.Contains(string(result.Stdout), processUnsupportedMarker) {
				return writeError(cmd, "unsupported_remote",
					"remote ps does not support GNU --sort options",
					"use `assh session exec -s "+sid+" -- \"ps aux\"` on this host")
			}

			processes := parseProcessList(result.Stdout)
			return writeJSON(cmd, map[string]any{
				"ok":        true,
				"sid":       sid,
				"count":     len(processes),
				"top":       top,
				"filter":    filter,
				"processes": processes,
			})
		},
	}

	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session id")
	cmd.Flags().StringVarP(&filter, "filter", "f", "", "filter by process name")
	cmd.Flags().IntVarP(&top, "top", "n", 20, "number of top processes (by CPU)")
	bindSSHOptions(cmd, &ssh, sshOptionFlags{jump: true})
	return cmd
}

func newSessionProcessKillCommand() *cobra.Command {
	var sid string
	var pid int
	var signal string
	ssh := defaultSSHOptions()

	cmd := &cobra.Command{
		Use:           "kill",
		Short:         "Signal a remote process",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noPositionalArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !remote.SafeSID(sid) {
				return writeInvalidArgs(cmd, "--sid is required", "")
			}
			if pid < 1 {
				return writeInvalidArgs(cmd, "--pid is required", "")
			}
			if pid == 1 {
				return writeError(cmd, "dangerous_command_requires_confirmation",
					"killing PID 1 (init/systemd) is blocked for safety", "")
			}

			sig := signal
			if sig == "" {
				sig = "TERM"
			}
			if !validProcessSignal(sig) {
				return writeInvalidArgs(cmd, "--signal must be a signal name or number", "")
			}

			entry, err := session.LoadRegistry(stateBaseDir(), sid)
			if err != nil {
				return writeError(cmd, "session_not_found", err.Error(), "")
			}

			if err := rejectByProfile(cmd, entry.Profile, "kill -"+sig+" "+strconv.Itoa(pid)); err != nil {
				return err
			}

			remoteCommand := "kill -" + sig + " " + strconv.Itoa(pid) +
				" 2>/dev/null && echo '{\"ok\":true,\"pid\":'" + strconv.Itoa(pid) + ",\"signal\":\"" + sig + "\"}'" +
				" || echo '{\"ok\":false,\"pid\":'" + strconv.Itoa(pid) + ",\"error\":\"kill failed\"}'"
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			result := runSSH(ctx, sessionSSHFromEntry(entry, ssh, 30), remoteCommand)
			if code := sshResultErrorCode(ctx.Err(), result); code != "" {
				return writeError(cmd, code, sshResultErrorMessage(ctx.Err(), result), "")
			}

			var killResult map[string]any
			if err := json.Unmarshal(result.Stdout, &killResult); err != nil {
				killResult = map[string]any{"ok": false, "error": "failed to parse kill result"}
			}
			killResult["sid"] = sid
			return writeJSON(cmd, killResult)
		},
	}

	cmd.Flags().StringVarP(&sid, "sid", "s", "", "session id")
	cmd.Flags().IntVarP(&pid, "pid", "p", 0, "process id to kill")
	cmd.Flags().StringVar(&signal, "signal", "TERM", "signal name (TERM, KILL, HUP, INT)")
	bindSSHOptions(cmd, &ssh, sshOptionFlags{jump: true})
	return cmd
}

var processSignalPattern = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]{0,15}|[1-9]\d{0,2})$`)

func validProcessSignal(signal string) bool {
	return processSignalPattern.MatchString(signal)
}

// processUnsupportedMarker marks a remote ps that lacks the GNU options the
// listing pipeline needs (macOS/BSD ps, BusyBox). Without it the awk stage
// would emit `[]` for a host whose ps simply failed, reading as "no processes".
const processUnsupportedMarker = "__ASSH_UNSUPPORTED__"

func remoteProcessListCommand(filter string, top int) string {
	// Probe first: the pipeline below hides a failing ps behind awk's exit
	// status, so an unsupported ps must be detected before it runs.
	cmd := `ps -eo pid --sort=-%cpu >/dev/null 2>&1 || { echo ` + processUnsupportedMarker + `; exit 0; }; ` +
		`ps -eo pid,ppid,user,rss,vsz,%cpu,%mem,etime,args --sort=-%cpu 2>/dev/null` +
		` | head -n $((` + strconv.Itoa(top) + ` + 1))`
	cmd += ` | awk -v filter=` + remote.SingleQuote(filter) + ` '
function json_escape(value) {
	gsub(/\\/, "\\\\", value)
	gsub(/"/, "\\\"", value)
	gsub(/\t/, "\\t", value)
	gsub(/\r/, "\\r", value)
	return value
}
BEGIN{filter=tolower(filter); printf "["}
NR==1{next}
{
	command=substr($0,index($0,$9))
	if (filter != "" && index(tolower(command), filter) == 0) next
	fmt="%s{\"pid\":%s,\"ppid\":%s,\"user\":\"%s\"" \
	   ",\"rss_kb\":%s,\"vsz_kb\":%s,\"cpu_pct\":%s,\"mem_pct\":%s" \
	   ",\"etime\":\"%s\",\"command\":\"%s\"}"
	printf fmt,(count++>0?",":""),$1,$2,json_escape($3),$4,$5,$6,$7,json_escape($8),json_escape(command)
}
END{print "]"}'`
	return cmd
}

func parseProcessList(stdout []byte) []any {
	text := string(stdout)
	if text == "" || text == "[]" {
		return make([]any, 0)
	}
	var processes []any
	if err := json.Unmarshal([]byte(text), &processes); err != nil {
		return make([]any, 0)
	}
	return processes
}
