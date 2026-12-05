package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/izzzzzi/agent-assh/internal/remote"
)

// InstallTmuxRemoteCommand returns the shell snippet that installs tmux using
// whichever package manager the remote host has. It is shared by `session
// open --install-tmux` and the connect bootstrap so both paths install tmux in
// exactly the same way.
func InstallTmuxRemoteCommand() string {
	// sudo exists only in the non-root branch: slim hosts and containers often
	// have no sudo at all, yet there the caller is typically root already and
	// can install directly. A non-root user without sudo cannot install tmux,
	// so that path fails early with the stable marker instead of a confusing
	// package-manager error. brew keeps running sudo-free because it refuses
	// root outright.
	return "SUDO=\"\"; " +
		"if [ \"$(id -u)\" != \"0\" ]; then " +
		"if command -v sudo >/dev/null 2>&1; then SUDO=\"sudo -n\"; " +
		"else echo tmux_install_failed >&2; exit 1; fi; " +
		"fi; " +
		"if command -v apt >/dev/null 2>&1; then " +
		"$SUDO apt update >/dev/null 2>&1 && $SUDO apt install -y tmux || " +
		"{ echo tmux_install_failed >&2; exit 1; }; " +
		"elif command -v dnf >/dev/null 2>&1; then " +
		"$SUDO dnf install -y tmux || { echo tmux_install_failed >&2; exit 1; }; " +
		"elif command -v yum >/dev/null 2>&1; then " +
		"$SUDO yum install -y tmux || { echo tmux_install_failed >&2; exit 1; }; " +
		"elif command -v apk >/dev/null 2>&1; then " +
		"$SUDO apk add tmux || { echo tmux_install_failed >&2; exit 1; }; " +
		"elif command -v pacman >/dev/null 2>&1; then " +
		"$SUDO pacman -Sy --noconfirm tmux || { echo tmux_install_failed >&2; exit 1; }; " +
		"elif command -v brew >/dev/null 2>&1; then " +
		"brew install tmux || { echo tmux_install_failed >&2; exit 1; }; " +
		"else echo tmux_missing >&2; exit 127; fi"
}

type Metadata struct {
	CreatedBy  string    `json:"created_by"`
	SID        string    `json:"sid"`
	Label      string    `json:"label"`
	TmuxName   string    `json:"tmux_name"`
	CreatedAt  time.Time `json:"created_at"`
	TTLSeconds int64     `json:"ttl_seconds"`
	ClientID   string    `json:"client_id,omitempty"`
}

type RegistryEntry struct {
	SID           string    `json:"sid"`
	Label         string    `json:"label"`
	Host          string    `json:"host"`
	User          string    `json:"user"`
	Port          int       `json:"port"`
	Identity      string    `json:"identity,omitempty"`
	Jump          string    `json:"jump,omitempty"`
	HostKeyPolicy string    `json:"host_key_policy"`
	ForcePTY      bool      `json:"force_pty"`
	TmuxName      string    `json:"tmux_name"`
	CreatedAt     time.Time `json:"created_at"`
	TTLSeconds    int64     `json:"ttl_seconds"`
	Seq           int       `json:"seq"`
	Profile       string    `json:"profile,omitempty"`
}

func NewMetadata(sid, label string, ttl time.Duration, clientID string) Metadata {
	return Metadata{
		CreatedBy:  "assh",
		SID:        sid,
		Label:      label,
		TmuxName:   "assh_" + sid,
		CreatedAt:  time.Now().UTC(),
		TTLSeconds: int64(ttl.Seconds()),
		ClientID:   clientID,
	}
}

func CanCleanup(m Metadata) bool {
	return m.CreatedBy == "assh" && remote.SafeSID(m.SID) && m.TmuxName == "assh_"+m.SID
}

func OpenRemoteCommand(metaJSON string, tmuxName string) (string, error) {
	if !strings.HasPrefix(tmuxName, "assh_") {
		return "", errors.New("tmux name must start with assh_")
	}
	sid := strings.TrimPrefix(tmuxName, "assh_")
	if err := validateSessionTarget(sid, tmuxName); err != nil {
		return "", err
	}

	sessionRoot := "~/.assh/sessions"
	sessionDir := sessionRoot + "/" + sid
	metaPath := sessionDir + "/meta.json"

	parts := []string{
		"command -v tmux >/dev/null 2>&1 || { echo tmux_missing >&2; exit 127; }",
		"mkdir -p " + sessionRoot,
		"mkdir -p " + sessionDir,
		"printf %s " + remote.SingleQuote(metaJSON) + " > " + metaPath,
		"tmux new-session -d -s " + remote.SingleQuote(tmuxName),
	}
	return strings.Join(parts, " && "), nil
}

func ExecRemoteCommand(sid, tmuxName string, seq int, command string, waitSeconds int) (string, error) {
	if err := validateSessionTarget(sid, tmuxName); err != nil {
		return "", err
	}
	if seq < 1 {
		return "", errors.New("seq must be positive")
	}
	if strings.TrimSpace(command) == "" {
		return "", errors.New("command required")
	}
	if waitSeconds < 1 {
		return "", errors.New("wait seconds must be positive")
	}

	dir := sessionDir(sid)
	seqText := strconv.Itoa(seq)
	waitText := strconv.Itoa(waitSeconds)
	out := dir + "/" + seqText + ".out"
	errPath := dir + "/" + seqText + ".err"
	rc := dir + "/" + seqText + ".rc"
	lineCount := lineCountCommand()
	wrapped := buildSessionExecWrap(command, out, errPath, rc)
	return "mkdir -p " + dir + " || exit $?; " +
		"rm -f " + rc + " || exit $?; " +
		"command -v tmux >/dev/null 2>&1 || { echo tmux_missing >&2; exit 127; }; " +
		"tmux has-session -t " + remote.SingleQuote(tmuxName) + " 2>/dev/null " +
		"|| { echo session_not_found >&2; exit 3; }; " +
		"tmux send-keys -t " + remote.SingleQuote(tmuxName) + " " + remote.SingleQuote(wrapped) + " Enter " +
		"|| { echo tmux_send_failed >&2; exit 3; }; " +
		quickPollSnippet(rc) +
		"i=0; while [ $i -lt " + waitText + " ] && [ ! -f " + rc + " ]; do i=$((i+1)); sleep 1; done; " +
		"test -f " + rc + " || { echo __ASSH_TIMEOUT__; exit 124; }; " +
		"printf '__ASSH_RC__=%s\\n' \"$(cat " + rc + ")\"; " +
		"printf '__ASSH_STDOUT_LINES__=%s\\n' \"$(" + lineCount + " " + out + ")\"; " +
		"printf '__ASSH_STDERR_LINES__=%s\\n' \"$(" + lineCount + " " + errPath + ")\"", nil
}

// quickPollSnippet checks for the rc file twice within the first half second,
// so a command that finishes at once does not pay the 1s tick of the main wait
// loop. Fractional sleep is not POSIX; where it is unsupported the error is
// discarded and the main loop takes over unchanged.
func quickPollSnippet(rc string) string {
	return "sleep 0.15 2>/dev/null; test -f " + rc + " || sleep 0.35 2>/dev/null; "
}

// AliveRemoteCommand reports whether the tmux session backing sid is still
// running. `connect --reuse` uses it to decide whether a registered session can
// be handed back instead of opening a second one.
//
// A missing tmux binary and a missing session are both failures here but must
// stay distinguishable: the caller treats "tmux is gone" as a reason to
// re-bootstrap, while "session is gone" is the ordinary case of a session that
// already exited. Exit 127 mirrors the tmux_missing convention used elsewhere in
// this package; exit 3 mirrors ExecRemoteCommand's session_not_found.
func AliveRemoteCommand(sid, tmuxName string) (string, error) {
	if err := validateSessionTarget(sid, tmuxName); err != nil {
		return "", err
	}
	return "command -v tmux >/dev/null 2>&1 || { echo tmux_missing >&2; exit 127; }; " +
		"tmux has-session -t " + remote.SingleQuote(tmuxName) + " 2>/dev/null " +
		"|| { echo session_not_found >&2; exit 3; }; " +
		"echo assh_session_alive", nil
}

// buildSessionExecWrap assembles the remote shell snippet that runs the user
// command inside a tmux window, captures its rc/stdout/stderr, and restores the
// exit builtin afterward. Kept separate so the caller stays readable.
func buildSessionExecWrap(command, out, errPath, rc string) string {
	return "__assh_exit_defined=0; exit() { return \"$1\"; } 2>/dev/null && __assh_exit_defined=1; " +
		"{ " + command + "; } > " + out + " 2> " + errPath + "; " +
		"__assh_rc=$?; " +
		"if [ \"$__assh_exit_defined\" = 1 ]; then unset -f exit 2>/dev/null || true; fi; " +
		"echo \"$__assh_rc\" > " + rc
}

func ReadRemoteCommand(sid string, seq int, stream string, offset int, limit int) (string, error) {
	if !remote.SafeSID(sid) {
		return "", errors.New("invalid session id")
	}
	if seq < 1 {
		return "", errors.New("seq must be positive")
	}
	if stream != "stdout" && stream != "stderr" {
		return "", errors.New("invalid stream")
	}
	if offset < 0 || offset == int(^uint(0)>>1) || limit < 1 {
		return "", errors.New("invalid pagination")
	}

	ext := "out"
	if stream == "stderr" {
		ext = "err"
	}
	file := sessionDir(sid) + "/" + strconv.Itoa(seq) + "." + ext
	start := offset + 1
	return "test -f " + file + " || { echo __ASSH_NOT_FOUND__; exit 0; }; " +
		"total=$(" + lineCountCommand() + " " + file + "); " +
		"tail -n +" + strconv.Itoa(start) + " " + file + " | head -n " + strconv.Itoa(limit) + "; " +
		"printf '\\n__ASSH_TOTAL_LINES__=%s\\n' \"$total\"", nil
}

func CloseRemoteCommand(sid, tmuxName string) (string, error) {
	if err := validateSessionTarget(sid, tmuxName); err != nil {
		return "", err
	}

	dir := sessionDir(sid)
	metaPath := dir + "/meta.json"
	return cleanupRemoteCommand(dir, metaPath, sid, tmuxName), nil
}

func GCRemoteCommand(sid, tmuxName string) (string, error) {
	if err := validateSessionTarget(sid, tmuxName); err != nil {
		return "", err
	}

	dir := sessionDir(sid)
	metaPath := dir + "/meta.json"
	return cleanupRemoteCommand(dir, metaPath, sid, tmuxName), nil
}

// cleanupRemoteCommand builds the shared close/gc remote snippet: validate
// metadata, kill the tmux session if present, and remove the session dir.
func cleanupRemoteCommand(dir, metaPath, sid, tmuxName string) string {
	quotedTmuxName := remote.SingleQuote(tmuxName)
	return "test -f " + metaPath + " || exit 0; " +
		"command -v tmux >/dev/null 2>&1 || { echo tmux_missing >&2; exit 127; }; " +
		metadataValidationCommand(metaPath, sid, tmuxName) + "; " +
		killSessionSnippet(quotedTmuxName) + "; " +
		"rm -rf " + dir
}

// killSessionSnippet kills the tmux session if it exists.
func killSessionSnippet(quotedTmuxName string) string {
	return "if tmux has-session -t " + quotedTmuxName + " 2>/dev/null; " +
		"then tmux kill-session -t " + quotedTmuxName + " || exit $?; fi"
}

func metadataValidationCommand(metaPath, sid, tmuxName string) string {
	createdBy := remote.SingleQuote(`"created_by"[[:space:]]*:[[:space:]]*"assh"`)
	sidPattern := remote.SingleQuote(`"sid"[[:space:]]*:[[:space:]]*"` + sid + `"`)
	tmuxPattern := remote.SingleQuote(`"tmux_name"[[:space:]]*:[[:space:]]*"` + tmuxName + `"`)
	return "grep -Eq " + createdBy + " " + metaPath + " && " +
		"grep -Eq " + sidPattern + " " + metaPath + " && " +
		"grep -Eq " + tmuxPattern + " " + metaPath + " " +
		"|| { echo metadata_validation_failed >&2; exit 3; }"
}

func lineCountCommand() string {
	return `awk 'END{print NR}'`
}

func validateSessionTarget(sid, tmuxName string) error {
	if !remote.SafeSID(sid) {
		return errors.New("invalid session id")
	}
	if tmuxName != "assh_"+sid {
		return errors.New("tmux name does not match session id")
	}
	return nil
}

func sessionDir(sid string) string {
	return "~/.assh/sessions/" + sid
}

func SaveRegistry(baseDir string, entry RegistryEntry) error {
	if !remote.SafeSID(entry.SID) {
		return errors.New("invalid session id")
	}
	dir := filepath.Join(baseDir, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, entry.SID+".json")
	tmp, err := os.CreateTemp(dir, entry.SID+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func LoadRegistry(baseDir, sid string) (RegistryEntry, error) {
	if !remote.SafeSID(sid) {
		return RegistryEntry{}, errors.New("invalid session id")
	}
	body, err := os.ReadFile(filepath.Join(baseDir, "sessions", sid+".json"))
	if err != nil {
		return RegistryEntry{}, err
	}
	var entry RegistryEntry
	if err := json.Unmarshal(body, &entry); err != nil {
		return RegistryEntry{}, err
	}
	if entry.SID != sid || entry.TmuxName != "assh_"+sid {
		return RegistryEntry{}, errors.New("invalid registry entry")
	}
	return entry, nil
}

// NextSeq allocates the next command sequence number for a session and persists
// it. Load, increment and save run under a lock file, so two `session exec`
// processes started at once cannot be handed the same number and overwrite each
// other's remote output files.
func NextSeq(baseDir, sid string) (RegistryEntry, error) {
	if !remote.SafeSID(sid) {
		return RegistryEntry{}, errors.New("invalid session id")
	}
	unlock, err := lockRegistry(filepath.Join(baseDir, "sessions", sid+".json.lock"))
	if err != nil {
		return RegistryEntry{}, err
	}
	defer unlock()
	entry, err := LoadRegistry(baseDir, sid)
	if err != nil {
		return RegistryEntry{}, err
	}
	entry.Seq++
	if err := SaveRegistry(baseDir, entry); err != nil {
		return RegistryEntry{}, err
	}
	return entry, nil
}

const (
	registryLockWait  = 5 * time.Second
	registryLockStale = 30 * time.Second
)

// lockRegistry takes an exclusive lock by creating path with O_EXCL, which is
// atomic on every platform assh ships for. The holder keeps it for one registry
// read-modify-write, i.e. microseconds.
// shortcut: a lock file older than registryLockStale is treated as abandoned by
// a crashed process and removed; switch to flock if a holder ever needs longer.
func lockRegistry(path string) (func(), error) {
	deadline := time.Now().Add(registryLockWait)
	for {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = file.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > registryLockStale {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("session registry is locked by another assh process")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func DeleteRegistry(baseDir, sid string) error {
	if !remote.SafeSID(sid) {
		return errors.New("invalid session id")
	}
	err := os.Remove(filepath.Join(baseDir, "sessions", sid+".json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func ListRegistry(baseDir string) ([]RegistryEntry, error) {
	dir := filepath.Join(baseDir, "sessions")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sessions []RegistryEntry
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		sid := strings.TrimSuffix(entry.Name(), ".json")
		session, err := LoadRegistry(baseDir, sid)
		if err == nil {
			sessions = append(sessions, session)
		}
	}
	return sessions, nil
}

func (m Metadata) Expired(now time.Time) bool {
	if m.TTLSeconds <= 0 {
		return false
	}
	return m.CreatedAt.Add(time.Duration(m.TTLSeconds) * time.Second).Before(now)
}
