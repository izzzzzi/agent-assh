package session

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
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
	ClientID      string    `json:"client_id,omitempty"`
	Opening       bool      `json:"opening,omitempty"`
	LastUsed      time.Time `json:"last_used"`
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
		"umask 077",
		"mkdir -p " + sessionRoot,
		"mkdir " + sessionDir,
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
	script := dir + "/" + seqText + ".sh"
	target := remote.SingleQuote("=" + tmuxName)
	// Send only a short source command through the interactive pane, including on PTY gateways.
	invoke := ". " + script
	if exitCommand.MatchString(command) {
		invoke = "( " + invoke + " )"
	}
	wrapped := invoke + " > " + out + " 2> " + errPath +
		"; __assh_rc=$?; rm -f " + script + "; echo \"$__assh_rc\" > " + rc
	return "umask 077; command -v tmux >/dev/null 2>&1 || { echo tmux_missing >&2; exit 127; }; " +
		"tmux has-session -t " + target + " 2>/dev/null || { echo session_not_found >&2; exit 3; }; " +
		"printf '%s\\n' " + remote.SingleQuote(command) + " > " + script + " || exit $?; " +
		"rm -f " + rc + " || exit $?; " +
		"tmux send-keys -t " + target + ": " + remote.SingleQuote(wrapped) +
		" Enter || { echo tmux_send_failed >&2; exit 3; }; " +
		quickPollSnippet(rc) +
		"i=0; while [ $i -lt " + waitText + " ] && [ ! -f " + rc + " ]; do i=$((i+1)); sleep 1; done; " +
		"test -f " + rc + " || { echo __ASSH_TIMEOUT__; exit 124; }; " +
		"printf '__ASSH_RC__=%s\\n' \"$(cat " + rc + ")\"; " +
		cacheLineCount(lineCount, out, "STDOUT") + "; " + cacheLineCount(lineCount, errPath, "STDERR"), nil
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

// An explicit exit must terminate its command without killing the persistent shell.
var exitCommand = regexp.MustCompile(`(^|[;&|()\s])exit([;&|()\s]|$)`)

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
	if offset < 0 || offset == math.MaxInt || limit < 1 {
		return "", errors.New("invalid pagination")
	}

	ext := "out"
	if stream == "stderr" {
		ext = "err"
	}
	base := sessionDir(sid) + "/" + strconv.Itoa(seq)
	file := base + "." + ext
	skip := strconv.Itoa(offset)
	end := strconv.Itoa(offset + min(limit, math.MaxInt-offset))
	forward := "head -n " + end + ` "$f"`
	if offset > 0 {
		// Limit input first so tail reads to EOF. FD 3 reports head failures
		// separately from the page on FD 4, including on shells without pipefail.
		forward = `{ err=$( { { ` + forward + ` || echo failed >&3; } | tail -n +` +
			strconv.Itoa(offset+1) + ` >&4; } 3>&1 ); } 4>&1 && test -z "$err"`
	}
	// BSD tail scans the prefix byte by byte for +N. Count before seeking
	// from EOF: background writers can outlive .rc and invalidate .lines.
	return "test -f " + file + " || { echo __ASSH_NOT_FOUND__; exit 0; }; " +
		"rc=''; if test -s " + base + ".rc; then read -r rc < " + base + ".rc || exit 3; fi; " +
		"f=" + file + "; total=''; size=''; small=0; " +
		`if test -n "$rc" && test -s "$f.lines" && ! test "$f" -nt "$f.lines"; then ` +
		`read -r total < "$f.lines" || total=''; fi; ` +
		`case "$total" in ''|*[!0123456789]*|0*) total=0;; esac; ` +
		`if test "${#total}" -gt 18 || test "$total" -le ` + end + `; then ` +
		`set -- $(wc -lc < "$f" && echo ok); test "$3" = ok || exit 3; total=$1; size=$2; ` +
		// For small files allow one partial row until the final byte is checked below.
		`if test -n "$rc" && test "$size" -gt 0 && test "$size" -le 262144 && command -v od >/dev/null; then ` +
		`small=1; total=$((total+1)); ` +
		// Two extra LFs mark a successful tail, even if a failed read already emitted one LF.
		`elif test "$size" -gt 0; then lf=$({ tail -c 1 "$f" && printf '\n\n'; } | wc -l) || exit 3; ` +
		`if test "$lf" -eq 2; then total=$((total+1)); else test "$lf" -eq 3 || exit 3; fi; fi; fi; ` +
		// BusyBox lacks --lines and may silently truncate long lines when seeking from EOF.
		`if test "$total" -le ` + skip + `; then :; ` +
		`elif test "$small" = 0 && test -n "$rc" && test "$total" -le ` + end + ` && ` +
		`tail --lines=1 </dev/null >/dev/null 2>&1; then ` +
		`left=$((total-` + skip + `)); tail -n "$left" "$f" || exit 3; else ` + forward + ` || exit 3; fi; ` +
		// Verify even empty pages. A newline appended during the probe changes the count.
		`if test "$small" = 1; then ` +
		`set -- $(od -An -tu1 -j "$((size-1))" -N 2 "$f" && echo ok); test "$2" = ok || exit 3; ` +
		`test "$1" != 10 || total=$((total-1)); ` +
		`elif test -n "$size" && { test -n "$rc" || test "$total" -le ` + skip + `; }; then ` +
		`after=$(wc -c < "$f") && test "$after" -eq "$size" || exit 3; fi; ` +
		"printf '\\n__ASSH_TOTAL_LINES__=%s:%s\\n' \"$total\" \"$rc\"", nil
}

func (e RegistryEntry) IdleSince() time.Time {
	if e.LastUsed.After(e.CreatedAt) {
		return e.LastUsed
	}
	return e.CreatedAt
}

func (e RegistryEntry) Expired(now time.Time) bool {
	return (Metadata{CreatedAt: e.IdleSince(), TTLSeconds: e.TTLSeconds}).Expired(now)
}

// A failed probe is not evidence that a session disappeared.
func presence(target string) string {
	return "command -v tmux >/dev/null 2>&1 || { echo tmux_missing >&2; exit 127; }; " +
		"live=1; why=$(LC_ALL=C tmux has-session -t " + target + " 2>&1) || case \"$why\" in " +
		"*'no server running on '*|*'no sessions'|*\"can't find session:\"*|*'No such file or directory'*) live=0;; " +
		"*) echo \"$why\" >&2; exit 3;; esac; "
}

func CloseRemoteCommand(sid, name string) (string, error) {
	return cleanupRemoteCommand(sid, name, 0)
}

func GCRemoteCommand(sid, name string, idle time.Duration) (string, error) {
	if idle < time.Second {
		return "", errors.New("idle threshold must be at least one second")
	}
	return cleanupRemoteCommand(sid, name, idle)
}

func cleanupRemoteCommand(sid, name string, idle time.Duration) (string, error) {
	if err := validateSessionTarget(sid, name); err != nil {
		return "", err
	}
	dir := sessionDir(sid)
	meta := dir + "/meta.json"
	target := remote.SingleQuote("=" + name)
	guard := ""
	if idle > 0 {
		// A detached single shell is the only safe automatic cleanup candidate.
		guard = "p=$(tmux list-panes -s -t " + target +
			" -F '#{session_attached}:#{pane_current_command}:#{session_activity}') || exit 3; " +
			"case \"$p\" in 0:bash:*|0:sh:*|0:zsh:*|0:dash:*) ;; *) echo session_busy >&2; exit 4;; esac; " +
			"t=${p##*:}; case \"${p#*:*:}\" in ''|*[!0-9]*) echo session_busy >&2; exit 4;; esac; " +
			"now=$(date +%s) || exit 3; test $((now-t)) -ge " + strconv.FormatInt(int64(idle/time.Second), 10) +
			" || { echo session_busy >&2; exit 4; }; " +
			"for f in " + dir + "/*.out; do " +
			"test ! -f \"$f\" || test -s \"${f%.out}.rc\" || { echo session_busy >&2; exit 4; }; done; "
	}
	return presence(target) +
		"if [ \"$live\" = 0 ] && [ ! -e " + dir + " ]; then exit 0; fi; " +
		"test -f " + meta + " && test ! -L " + dir + " && test ! -L " + meta +
		" || { echo metadata_validation_failed >&2; exit 3; }; " +
		metadataValidationCommand(meta, sid, name) + "; " +
		"if [ \"$live\" = 1 ]; then " + guard + "tmux kill-session -t " + target + " || exit $?; " + presence(target) +
		"test \"$live\" = 0 || exit 3; fi; rm -rf " + dir, nil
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
	return loadEntry(baseDir, "sessions", sid)
}

func loadEntry(baseDir, folder, sid string) (RegistryEntry, error) {
	if !remote.SafeSID(sid) {
		return RegistryEntry{}, errors.New("invalid session id")
	}
	body, err := os.ReadFile(filepath.Join(baseDir, folder, sid+".json"))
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
	return recordActivity(baseDir, sid, true)
}

func Touch(baseDir, sid string) error {
	_, err := recordActivity(baseDir, sid, false)
	return err
}

func recordActivity(baseDir, sid string, allocate bool) (RegistryEntry, error) {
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
	entry.LastUsed = time.Now().UTC()
	if allocate {
		entry.Seq++
	}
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

// ArchiveRegistry keeps local export possible without exposing a closed SID to session list.
func ArchiveRegistry(base, sid string) error {
	if !remote.SafeSID(sid) {
		return errors.New("invalid session id")
	}
	src := filepath.Join(base, "sessions", sid+".json")
	unlock, err := lockRegistry(src + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	dir := filepath.Join(base, "closed")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	err = os.Rename(src, filepath.Join(dir, sid+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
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

// Persist the intent first. A dropped SSH response must leave a recoverable SID.
func PrepareOpen(base string, m Metadata, e *RegistryEntry) (string, error) {
	body, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	command, err := OpenRemoteCommand(string(body), m.TmuxName)
	if err != nil {
		return "", err
	}
	e.SID, e.Label, e.TmuxName = m.SID, m.Label, m.TmuxName
	e.CreatedAt, e.TTLSeconds, e.ClientID = m.CreatedAt, m.TTLSeconds, m.ClientID
	e.Opening = true
	return command, SaveRegistry(base, *e)
}

func RecoveryHint(sid string) string {
	return "open not confirmed; check session list and clean up with assh session close -s " + sid
}

func DiscoverRemoteCommand() string {
	return "rows=$(LC_ALL=C tmux list-sessions -F " +
		"'#{session_name} #{session_attached} #{session_windows} #{session_activity}' 2>&1) || " +
		"case \"$rows\" in *'no server running on '*|*'no sessions'|*'No such file or directory'*) exit 0;; " +
		"*) exit 3;; esac; " +
		"printf '%s\\n' \"$rows\" | grep '^assh_' || true"
}

func cacheLineCount(awk, file, stream string) string {
	return "n=$(" + awk + " " + file + ") || exit 3; echo \"$n\" > " + file + ".lines; " +
		"printf '__ASSH_" + stream + "_LINES__=%s\\n' \"$n\""
}
