package session

import (
	"strings"

	"github.com/izzzzzi/agent-assh/internal/remote"
)

// Keep a single candidate cheap even on a server with many tmux sessions.
func AliveRemoteCommand(sid, tmuxName string) (string, error) {
	if err := validateSessionTarget(sid, tmuxName); err != nil {
		return "", err
	}
	return "command -v tmux >/dev/null 2>&1 || { echo tmux_missing >&2; exit 127; }; " +
		"tmux has-session -t " + remote.SingleQuote("="+tmuxName) + " 2>/dev/null " +
		"|| { echo session_not_found >&2; exit 3; }; " +
		"echo assh_session_alive", nil
}

const (
	liveBegin = "__ASSH_LIVE_BEGIN__"
	liveEnd   = "__ASSH_LIVE_END__"
)

func LiveNamesRemoteCommand() string {
	return "echo " + liveBegin + "; tmux list-sessions -F 'live:#{session_name}' && echo " + liveEnd
}

// PTY gateways can print a banner or a logout message outside the markers.
func ParseLiveNames(stdout []byte) map[string]bool {
	_, names, started := strings.Cut("\n"+string(stdout)+"\n", "\n"+liveBegin+"\n")
	names, _, ended := strings.Cut(names, "\n"+liveEnd+"\n")
	if !started || !ended {
		return nil
	}
	live := make(map[string]bool)
	for _, line := range strings.Split(names, "\n") {
		name, ok := strings.CutPrefix(line, "live:")
		if !ok {
			return nil
		}
		live[name] = true
	}
	return live
}
