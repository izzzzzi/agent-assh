package session

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMetadataJSON(t *testing.T) {
	metadata := Metadata{
		CreatedBy: "assh",
		SID:       "abcdef12",
		Label:     "deploy",
		TmuxName:  "assh_abcdef12",
		CreatedAt: time.Date(2026, 5, 14, 10, 0, 0, 0, time.UTC),
	}

	data, err := json.Marshal(metadata)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	var got Metadata
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	if got.CreatedBy != "assh" {
		t.Fatalf("CreatedBy = %q, want %q", got.CreatedBy, "assh")
	}
	if got.TmuxName != "assh_abcdef12" {
		t.Fatalf("TmuxName = %q, want %q", got.TmuxName, "assh_abcdef12")
	}
}

func TestNewMetadata(t *testing.T) {
	before := time.Now().UTC()
	metadata := NewMetadata("abcdef12", "deploy", 2*time.Hour, "client-1")
	after := time.Now().UTC()

	if metadata.CreatedBy != "assh" {
		t.Fatalf("CreatedBy = %q, want %q", metadata.CreatedBy, "assh")
	}
	if metadata.SID != "abcdef12" {
		t.Fatalf("SID = %q, want %q", metadata.SID, "abcdef12")
	}
	if metadata.Label != "deploy" {
		t.Fatalf("Label = %q, want %q", metadata.Label, "deploy")
	}
	if metadata.TmuxName != "assh_abcdef12" {
		t.Fatalf("TmuxName = %q, want %q", metadata.TmuxName, "assh_abcdef12")
	}
	if metadata.CreatedAt.Location() != time.UTC {
		t.Fatalf("CreatedAt location = %v, want UTC", metadata.CreatedAt.Location())
	}
	if metadata.CreatedAt.Before(before) || metadata.CreatedAt.After(after) {
		t.Fatalf("CreatedAt = %v, want between %v and %v", metadata.CreatedAt, before, after)
	}
	if metadata.TTLSeconds != 7200 {
		t.Fatalf("TTLSeconds = %d, want 7200", metadata.TTLSeconds)
	}
	if metadata.ClientID != "client-1" {
		t.Fatalf("ClientID = %q, want %q", metadata.ClientID, "client-1")
	}
}

func TestCanCleanupRequiresAsshMarkerAndSafeSID(t *testing.T) {
	good := Metadata{CreatedBy: "assh", SID: "abcdef12", TmuxName: "assh_abcdef12"}
	if !CanCleanup(good) {
		t.Fatalf("CanCleanup(good) = false, want true")
	}

	bad := good
	bad.CreatedBy = "other"
	if CanCleanup(bad) {
		t.Fatalf("CanCleanup(bad CreatedBy) = true, want false")
	}

	bad = good
	bad.SID = "../bad"
	bad.TmuxName = "assh_../bad"
	if CanCleanup(bad) {
		t.Fatalf("CanCleanup(bad unsafe SID) = true, want false")
	}
}

func TestOpenRemoteCommandUsesValidatedSIDAndQuotedValues(t *testing.T) {
	metaJSON := `{"sid":"abcdef12","label":"don't/use"}`
	got, err := OpenRemoteCommand(metaJSON, "assh_abcdef12")
	if err != nil {
		t.Fatalf("OpenRemoteCommand() error = %v", err)
	}

	for _, want := range []string{
		`mkdir -p ~/.assh/sessions`,
		`mkdir ~/.assh/sessions/abcdef12`,
		`printf %s '{"sid":"abcdef12","label":"don'"'"'t/use"}' > ~/.assh/sessions/abcdef12/meta.json`,
		"tmux new-session -d -s 'assh_abcdef12'",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("OpenRemoteCommand() = %q, want to contain %q", got, want)
		}
	}
}

func TestOpenRemoteCommandChecksTmuxBeforeCreatingSession(t *testing.T) {
	meta := NewMetadata("abcdef12", "deploy", time.Hour, "")
	body, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	cmd, err := OpenRemoteCommand(string(body), meta.TmuxName)
	if err != nil {
		t.Fatalf("OpenRemoteCommand() error = %v", err)
	}
	if !strings.Contains(cmd, "command -v tmux") {
		t.Fatalf("remote open command does not check tmux: %s", cmd)
	}
	if strings.Index(cmd, "command -v tmux") > strings.Index(cmd, "tmux new-session") {
		t.Fatalf("tmux check must happen before tmux new-session: %s", cmd)
	}
}

func TestOpenRemoteCommandRejectsInvalidTmuxNames(t *testing.T) {
	for _, tmuxName := range []string{
		"assh_abcdef12;touch_bad",
		"assh_../bad",
		"tmux_abcdef12",
		"assh_",
	} {
		t.Run(tmuxName, func(t *testing.T) {
			if _, err := OpenRemoteCommand(`{"sid":"abcdef12"}`, tmuxName); err == nil {
				t.Fatalf("OpenRemoteCommand() error = nil, want error")
			}
		})
	}
}

func TestExecRemoteCommandWritesSeqFiles(t *testing.T) {
	got, err := ExecRemoteCommand("abcdef12", "assh_abcdef12", 3, "echo a; echo b", 120)
	if err != nil {
		t.Fatalf("ExecRemoteCommand() error = %v", err)
	}

	for _, want := range []string{
		"~/.assh/sessions/abcdef12/3.out",
		"~/.assh/sessions/abcdef12/3.err",
		"~/.assh/sessions/abcdef12/3.rc",
		"echo a; echo b",
		". ~/.assh/sessions/abcdef12/3.sh > ~/.assh/sessions/abcdef12/3.out 2> ~/.assh/sessions/abcdef12/3.err",
		"command -v tmux",
		"tmux has-session",
		"tmux send-keys",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("ExecRemoteCommand() = %q, want to contain %q", got, want)
		}
	}
}

func TestExecRemoteCommandUsesConfiguredWaitSeconds(t *testing.T) {
	cmd, err := ExecRemoteCommand("abcdef12", "assh_abcdef12", 1, "true", 7)
	if err != nil {
		t.Fatalf("ExecRemoteCommand() error = %v", err)
	}
	if !strings.Contains(cmd, "while [ $i -lt 7 ]") {
		t.Fatalf("command does not use configured wait: %s", cmd)
	}
}

func TestExecRemoteCommandRejectsUnsafeInputs(t *testing.T) {
	tests := []struct {
		name     string
		sid      string
		tmuxName string
		seq      int
		command  string
	}{
		{name: "bad sid", sid: "../bad", tmuxName: "assh_../bad", seq: 1, command: "pwd"},
		{name: "bad tmux metachar", sid: "abcdef12", tmuxName: "assh_abcdef12;touch_bad", seq: 1, command: "pwd"},
		{name: "mismatched tmux", sid: "abcdef12", tmuxName: "assh_abcdef13", seq: 1, command: "pwd"},
		{name: "bad seq", sid: "abcdef12", tmuxName: "assh_abcdef12", seq: 0, command: "pwd"},
		{name: "empty command", sid: "abcdef12", tmuxName: "assh_abcdef12", seq: 1, command: "  "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ExecRemoteCommand(tt.sid, tt.tmuxName, tt.seq, tt.command, 120); err == nil {
				t.Fatalf("ExecRemoteCommand() error = nil, want error")
			}
		})
	}
}

func TestExecRemoteCommandRejectsInvalidWaitSeconds(t *testing.T) {
	if _, err := ExecRemoteCommand("abcdef12", "assh_abcdef12", 1, "pwd", 0); err == nil {
		t.Fatalf("ExecRemoteCommand() error = nil, want error")
	}
}

func TestReadRemoteCommandBuildsPagedRead(t *testing.T) {
	got, err := ReadRemoteCommand("abcdef12", 3, "stderr", 4, 10)
	if err != nil {
		t.Fatalf("ReadRemoteCommand() error = %v", err)
	}

	for _, want := range []string{
		"~/.assh/sessions/abcdef12/3.err",
		"__ASSH_NOT_FOUND__",
		"tail -n +5",
		"tail --lines=1",
		"tail -n \"$left\"",
		"head -n 14",
		"__ASSH_TOTAL_LINES__",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("ReadRemoteCommand() = %q, want to contain %q", got, want)
		}
	}
}

func readFixture(t *testing.T) func(string, string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires a POSIX shell")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	dir = filepath.Join(dir, ".assh", "sessions", "abcdef12")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadRemoteCommandPages(t *testing.T) {
	write := readFixture(t)
	for _, tt := range []struct {
		name, data, lines, rc string
		offset, limit         int
		want                  string
	}{
		{"last", "a\nb\r\n\nc\x00", "4", "7\n", 1, 3, "b\r\n\nc\x00\n__ASSH_TOTAL_LINES__=4:7\n"},
		{"first stale count", "a\nb\nc\n", "1", "0\n", 0, 2, "a\nb\n\n__ASSH_TOTAL_LINES__=3:0\n"},
		{"appended", "a\nb\nc\n", "2", "0\n", 1, 1, "b\n\n__ASSH_TOTAL_LINES__=3:0\n"},
		{"late append", strings.Repeat("1234567\n", 32768) + "a\nb\nc", "32770", "0\n",
			32768, 2, "a\nb\n\n__ASSH_TOTAL_LINES__=32771:0\n"},
		{"wrong count", "a\nb\nc\n", "4", "0\n", 2, 2, "c\n\n__ASSH_TOTAL_LINES__=3:0\n"},
		{"bad cache", "a\nb\n", "1+2", "0\n", 1, 1, "b\n\n__ASSH_TOTAL_LINES__=2:0\n"},
		{"running", "a\nb\nc", "2", "", 1, 3, "b\nc\n__ASSH_TOTAL_LINES__=3:\n"},
		{"past end", "a\n", "1", "0\n", math.MaxInt - 1, 4, "\n__ASSH_TOTAL_LINES__=1:0\n"},
	} {
		write("1.out", tt.data)
		write("1.out.lines", tt.lines+"\n")
		write("1.rc", tt.rc)
		cmd, err := ReadRemoteCommand("abcdef12", 1, "stdout", tt.offset, tt.limit)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := exec.Command("sh", "-c", cmd).CombinedOutput(); err != nil || string(got) != tt.want {
			t.Fatalf("%s: read = %q, %v, want %q", tt.name, got, err, tt.want)
		}
	}
}

func TestReadRemoteCommandFailures(t *testing.T) {
	write := readFixture(t)
	long := strings.Repeat("x", 256<<10) + "\nb"
	grow := `wc() { command wc "$@" || return 73; if test "$1" = -lc; then printf 'b\nc\nd\n' >> "$f"; fi; }`
	appendLF := `tail() { if test "$1" = -c; then printf '\n' >> "$3"; fi; command tail "$@"; }`
	failWC := `n=$(wc -c < ~/.assh/sessions/abcdef12/2.out); ` +
		`tail() { case "$1" in --lines=1) return 0;; -n) printf 'c\n' >> "$3";; esac; command tail "$@"; }; ` +
		`wc() { if test "$1" = -c; then echo "$n"; return 73; fi; command wc "$@"; }`
	failTail := `tail() { if test "$1" = -c; then `
	rest := `return 73; fi; command tail "$@"; }`
	for _, tt := range []struct {
		name, data, inject string
		offset, limit      int
		want               string
	}{
		{"bounded append", "a\n", grow, 0, 2, "a\nb\n"},
		{"newline during probe", long, appendLF, 1, 1, ""},
		{"running append", long, `: > ~/.assh/sessions/abcdef12/2.rc; ` + appendLF, 1, 1, ""},
		{"forward head", "a\nb\nc\nd\n", `head() { printf 'a\nBAD'; return 73; }`, 1, 2, "BAD"},
		{"forward tail", "a\nb\nc\nd\n",
			`tail() { if test "$1" = -n; then printf BAD; return 73; fi; command tail "$@"; }`, 1, 2, "BAD"},
		{"tail -c", long + "\n", failTail + rest, 1, 1, ""},
		{"partial tail -c", long + "\n", failTail + `printf '\n'; ` + rest, 1, 1, ""},
		{"wc -c after append", long + "\n", failWC, 1, 1, "c\n"},
		{"partial od", "a\nb\n", `od() { printf '10\n'; return 73; }`, 1, 2, "b\n"},
		{"two bytes", "a\nb\n", `od() { printf '10 88\n'; }`, 1, 2, "b\n"},
		{"truncated", "a\nb\n", `od() { :; }`, 1, 2, "b\n"},
	} {
		write("2.rc", "0\n")
		write("2.out", tt.data)
		cmd, err := ReadRemoteCommand("abcdef12", 2, "stdout", tt.offset, tt.limit)
		if err != nil {
			t.Fatal(err)
		}
		proc := exec.Command("sh", "-c", tt.inject+"; "+cmd)
		got, err := proc.CombinedOutput()
		if err == nil || proc.ProcessState.ExitCode() != 3 || string(got) != tt.want {
			t.Errorf("%s returned %q, %v, want %q and exit 3", tt.name, got, err, tt.want)
		}
	}
}

func TestReadRemoteCommandRejectsUnsafeInputs(t *testing.T) {
	tests := []struct {
		name   string
		sid    string
		seq    int
		stream string
		offset int
		limit  int
	}{
		{name: "bad sid", sid: "../bad", seq: 1, stream: "stdout", offset: 0, limit: 1},
		{name: "bad seq", sid: "abcdef12", seq: 0, stream: "stdout", offset: 0, limit: 1},
		{name: "bad stream", sid: "abcdef12", seq: 1, stream: "bad", offset: 0, limit: 1},
		{name: "bad offset", sid: "abcdef12", seq: 1, stream: "stdout", offset: -1, limit: 1},
		{name: "offset overflow", sid: "abcdef12", seq: 1, stream: "stdout", offset: int(^uint(0) >> 1), limit: 1},
		{name: "bad limit", sid: "abcdef12", seq: 1, stream: "stdout", offset: 0, limit: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ReadRemoteCommand(tt.sid, tt.seq, tt.stream, tt.offset, tt.limit); err == nil {
				t.Fatalf("ReadRemoteCommand() error = nil, want error")
			}
		})
	}
}

func TestCloseRemoteCommandChecksMarker(t *testing.T) {
	got, err := CloseRemoteCommand("abcdef12", "assh_abcdef12")
	if err != nil {
		t.Fatalf("CloseRemoteCommand() error = %v", err)
	}

	for _, want := range []string{
		"command -v tmux",
		"created_by",
		"assh",
		"tmux has-session",
		"tmux kill-session",
		"rm -rf ~/.assh/sessions/abcdef12",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("CloseRemoteCommand() = %q, want to contain %q", got, want)
		}
	}
	if strings.Contains(got, "kill-session -t '=assh_abcdef12' 2>/dev/null || true") {
		t.Fatalf("CloseRemoteCommand() suppresses kill-session failure: %q", got)
	}
	if !strings.Contains(got, "tmux kill-session -t '=assh_abcdef12' || exit $?") {
		t.Fatalf("CloseRemoteCommand() does not propagate kill-session failure: %q", got)
	}
}

func TestGCRemoteCommandValidatesMetadataBeforeDelete(t *testing.T) {
	cmd, err := GCRemoteCommand("abcdef12", "assh_abcdef12", time.Hour)
	if err != nil {
		t.Fatalf("GCRemoteCommand() error = %v", err)
	}
	for _, want := range []string{
		"meta.json",
		"grep -Eq",
		"created_by",
		"sid",
		"tmux_name",
		"tmux kill-session -t '=assh_abcdef12'",
		"rm -rf ~/.assh/sessions/abcdef12",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("GCRemoteCommand missing %q: %s", want, cmd)
		}
	}
	if strings.Contains(cmd, "grep -q") {
		t.Fatalf("GCRemoteCommand uses grep metadata validation: %s", cmd)
	}
}

func TestCloseRemoteCommandRejectsUnsafeInputs(t *testing.T) {
	for _, tt := range []struct {
		name     string
		sid      string
		tmuxName string
	}{
		{name: "bad sid", sid: "../bad", tmuxName: "assh_../bad"},
		{name: "missing prefix", sid: "abcdef12", tmuxName: "tmux_abcdef12"},
		{name: "mismatched", sid: "abcdef12", tmuxName: "assh_abcdef13"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := CloseRemoteCommand(tt.sid, tt.tmuxName); err == nil {
				t.Fatalf("CloseRemoteCommand() error = nil, want error")
			}
		})
	}
}

func TestExpired(t *testing.T) {
	now := time.Date(2026, 5, 14, 12, 0, 0, 0, time.UTC)
	metadata := Metadata{
		CreatedAt:  now.Add(-2 * time.Hour),
		TTLSeconds: 3600,
	}

	if !metadata.Expired(now) {
		t.Fatalf("Expired() = false, want true")
	}
}

func TestExpiredReturnsFalseWhenTTLNotPositive(t *testing.T) {
	now := time.Date(2026, 5, 14, 12, 0, 0, 0, time.UTC)

	for _, ttl := range []int64{0, -1} {
		metadata := Metadata{
			CreatedAt:  now.Add(-2 * time.Hour),
			TTLSeconds: ttl,
		}

		if metadata.Expired(now) {
			t.Fatalf("Expired() with TTLSeconds %d = true, want false", ttl)
		}
	}
}

func TestAliveRemoteCommandRejectsInvalidTarget(t *testing.T) {
	tests := []struct {
		name     string
		sid      string
		tmuxName string
	}{
		{name: "unsafe sid", sid: "../etc", tmuxName: "assh_../etc"},
		{name: "mismatched tmux name", sid: "aabbccdd", tmuxName: "assh_deadbeef"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := AliveRemoteCommand(test.sid, test.tmuxName); err == nil {
				t.Fatal("AliveRemoteCommand() error = nil, want validation error")
			}
		})
	}
}

// TestAliveRemoteCommandDistinguishesTmuxFromSession keeps the two failure
// modes apart: a host without tmux (127) is a reason to re-bootstrap, while a
// session that already exited (3) is the ordinary case.
func TestAliveRemoteCommandDistinguishesTmuxFromSession(t *testing.T) {
	command, err := AliveRemoteCommand("aabbccdd", "assh_aabbccdd")
	if err != nil {
		t.Fatalf("AliveRemoteCommand() error = %v", err)
	}
	for _, want := range []string{
		"command -v tmux",
		"exit 127",
		"tmux has-session -t '=assh_aabbccdd'",
		"exit 3",
		"assh_session_alive",
	} {
		if !strings.Contains(command, want) {
			t.Fatalf("command missing %q:\n%s", want, command)
		}
	}
}

func TestNextSeqIsUniqueUnderConcurrency(t *testing.T) {
	dir := t.TempDir()
	const sid = "abcdef12"
	if err := SaveRegistry(dir, RegistryEntry{SID: sid, TmuxName: "assh_" + sid}); err != nil {
		t.Fatal(err)
	}
	const workers = 24
	seqs := make(chan int, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			entry, err := NextSeq(dir, sid)
			errs <- err
			seqs <- entry.Seq
		}()
	}
	seen := map[int]bool{}
	for i := 0; i < workers; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
		seq := <-seqs
		if seen[seq] {
			t.Fatalf("seq %d handed out twice", seq)
		}
		seen[seq] = true
	}
	if entry, _ := LoadRegistry(dir, sid); entry.Seq != workers {
		t.Fatalf("final seq=%d want %d", entry.Seq, workers)
	}
}
