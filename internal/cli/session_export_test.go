package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/izzzzzi/agent-assh/internal/state"
	"github.com/izzzzzi/agent-assh/internal/transport"
)

func TestSessionExportFetchBatchesCompletedOutputs(t *testing.T) {
	if _, err := exec.LookPath("tar"); runtime.GOOS == "windows" || err != nil {
		t.Skip("requires a POSIX shell and tar")
	}
	const sid = "abcdef12"
	writeTestSessionRegistry(t, sid)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".assh", "sessions", sid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := session.NextSeq(stateBaseDir(), sid); err != nil {
			t.Fatal(err)
		}
	}
	first := strings.Repeat("x\r\n", 1000)
	for name, data := range map[string]string{
		"1.rc": "0\n", "1.out": first + "last", "1.err": "",
		"2.rc": "7\n", "2.out": "\n", "2.err": "pass" + "word=private-value\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setMockSSH(t, `echo called >> "$HOME/calls"; for arg; do :; done; exec sh -c "$arg"`)
	args := []string{"session", "export", "--fetch", "-s", sid}
	got := executeSessionJSON(t, args)
	if calls, err := os.ReadFile(filepath.Join(home, "calls")); err != nil || string(calls) != "called\n" {
		t.Fatalf("SSH calls = %q, err = %v", calls, err)
	}
	pages, err := state.NewSessionOutputStore(stateBaseDir()).List(sid)
	if err != nil || len(pages) != 5 || pages[0].TotalLines != 0 || pages[1].Content != first ||
		pages[2].Offset != 1000 || pages[2].TotalLines != 1001 || pages[2].Content != "last" ||
		!strings.Contains(pages[3].Content, "[REDACTED:secret]") || pages[4].Content != "\n" {
		t.Fatalf("incorrect cached pages: %+v, %v", pages, err)
	}
	files := readCLITarGz(t, got["archive"].(string))
	if !strings.Contains(files["outputs/seq-1-stdout-offset-1000-limit-1000.json"], `"content": "last"`) {
		t.Fatal("missing last page in exported archive")
	}
	for _, tc := range []struct{ file, code, message string }{
		{"2.err", "output_not_found", "missing seq 2 stderr"},
		{"2.rc", "command_failed", "could not fetch completed seq 2 (stdout)"},
	} {
		if err := os.Remove(filepath.Join(dir, tc.file)); err != nil {
			t.Fatal(err)
		}
		if got := executeSessionJSONError(t, args); got["error"] != tc.code || got["message"] != tc.message {
			t.Fatalf("missing %s: %v", tc.file, got)
		}
	}
}

func TestExportRejectsMalformedBatches(t *testing.T) {
	const sid = "abcdef12"
	batch := func(first tar.Header) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		if err := tw.WriteHeader(&first); err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(&tar.Header{Name: "1.err", Size: 1024}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(make([]byte, 1024)); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	data := batch(tar.Header{Name: "1.out"})
	if len(parseExportBatch(sid, 1, 1, data)) != 2 {
		t.Fatal("valid archive rejected")
	}
	for name, invalid := range map[string][]byte{
		"missing trailer": data[:len(data)-1024],
		"extra data":      append(data, data...),
		"wrong order":     batch(tar.Header{Name: "1.err"}),
		"traversal":       batch(tar.Header{Name: "../1.out"}),
		"symlink":         batch(tar.Header{Name: "1.out", Typeflag: tar.TypeSymlink, Linkname: "1.err"}),
	} {
		if parseExportBatch(sid, 1, 1, invalid) != nil {
			t.Fatalf("accepted %s", name)
		}
	}
}

func TestSessionExportRejectsUnknownSession(t *testing.T) {
	t.Setenv("ASSH_STATE_DIR", t.TempDir())

	args := []string{"session", "export", "--sid", "abcdef12", "--output", filepath.Join(t.TempDir(), "missing.tar.gz")}
	got := executeSessionJSONError(t, args)
	if got["ok"] != false || got["error"] != "session_not_found" {
		t.Fatalf("unexpected response: %#v", got)
	}
}

func TestSessionExportIsLocalOnly(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	if err := state.NewSessionOutputStore(stateBaseDir()).Write(state.SessionOutputPage{
		SID:        "abcdef12",
		Seq:        1,
		Stream:     "stdout",
		Offset:     0,
		Limit:      50,
		TotalLines: 1,
		Content:    "hello\n",
	}); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(context.Context, transport.SSHCommand, string) transport.Result {
		t.Fatalf("runSSH called during local export")
		return transport.Result{}
	}

	archivePath := filepath.Join(t.TempDir(), "session.tar.gz")
	got := executeSessionJSON(t, []string{"session", "export", "--sid", "abcdef12", "--output", archivePath})
	if got["ok"] != true || got["sid"] != "abcdef12" || got["session"] != "deploy" || got["archive"] != archivePath {
		t.Fatalf("unexpected response: %#v", got)
	}
	if got["bytes"].(float64) == 0 {
		t.Fatalf("expected archive bytes: %#v", got)
	}
	files := got["included_files"].([]any)
	if len(files) == 0 {
		t.Fatalf("expected included files: %#v", got)
	}
}

func TestSessionReadCachesOutputForExport(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(context.Context, transport.SSHCommand, string) transport.Result {
		return transport.Result{Stdout: []byte("line-a\nline-b\n\n__ASSH_TOTAL_LINES__=2\n"), ExitCode: 0}
	}

	readArgs := []string{
		"session", "read", "--sid", "abcdef12",
		"--seq", "1", "--stream", "stdout", "--limit", "50",
	}
	got := executeSessionJSON(t, readArgs)
	if got["ok"] != true {
		t.Fatalf("unexpected response: %#v", got)
	}
	pages, err := state.NewSessionOutputStore(stateBaseDir()).List("abcdef12")
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(pages) != 1 || pages[0].Seq != 1 || pages[0].Stream != "stdout" || pages[0].Content != "line-a\nline-b\n" {
		t.Fatalf("unexpected cached pages: %#v", pages)
	}
}

func TestSessionReadCachesMultiplePagesForExport(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(context.Context, transport.SSHCommand, string) transport.Result {
		return transport.Result{Stdout: []byte("line-a\nline-b\nline-c\n\n__ASSH_TOTAL_LINES__=3\n"), ExitCode: 0}
	}

	page1 := []string{
		"session", "read", "--sid", "abcdef12",
		"--seq", "1", "--stream", "stdout",
		"--offset", "0", "--limit", "2",
	}
	got := executeSessionJSON(t, page1)
	if got["ok"] != true {
		t.Fatalf("unexpected response: %#v", got)
	}
	page2 := []string{
		"session", "read", "--sid", "abcdef12",
		"--seq", "1", "--stream", "stdout",
		"--offset", "2", "--limit", "1",
	}
	got = executeSessionJSON(t, page2)
	if got["ok"] != true {
		t.Fatalf("unexpected response: %#v", got)
	}
	pages, err := state.NewSessionOutputStore(stateBaseDir()).List("abcdef12")
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(pages) != 2 {
		t.Fatalf("expected two cached pages, got %#v", pages)
	}
	if pages[0].Offset != 0 || pages[1].Offset != 2 {
		t.Fatalf("unexpected cached page offsets: %#v", pages)
	}
}

func TestSessionExportArchiveContainsCachedRead(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	store := state.NewSessionOutputStore(stateBaseDir())
	for _, page := range []state.SessionOutputPage{
		{SID: "abcdef12", Seq: 1, Stream: "stdout", Offset: 0, Limit: 50, TotalLines: 3, Content: "hello\n"},
		{SID: "abcdef12", Seq: 1, Stream: "stdout", Offset: 2, Limit: 1, TotalLines: 3, Content: "world\n"},
	} {
		if err := store.Write(page); err != nil {
			t.Fatalf("Write() error = %v", err)
		}
	}
	archivePath := filepath.Join(t.TempDir(), "session.tar.gz")

	got := executeSessionJSON(t, []string{"session", "export", "--sid", "abcdef12", "--output", archivePath})
	if got["ok"] != true {
		t.Fatalf("unexpected response: %#v", got)
	}

	files := readCLITarGz(t, archivePath)
	if !strings.Contains(files["outputs/seq-1-stdout-offset-0-limit-50.json"], `"content": "hello\n"`) {
		t.Fatalf("archive missing hello output: %#v", files)
	}
	if !strings.Contains(files["outputs/seq-1-stdout-offset-2-limit-1.json"], `"content": "world\n"`) {
		t.Fatalf("archive missing world output: %#v", files)
	}
}

func TestPromptManifestIncludesSessionExportCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCommand()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"help"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(out.String(), "assh session export -s SID --output session.tar.gz") {
		t.Fatalf("prompt manifest missing session export command in %s", out.String())
	}
}

func readCLITarGz(t *testing.T, path string) map[string]string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("gzip.NewReader() error = %v", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	files := map[string]string{}
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar.Next() error = %v", err)
		}
		content, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("ReadAll() error = %v", err)
		}
		files[header.Name] = string(content)
	}
	return files
}
