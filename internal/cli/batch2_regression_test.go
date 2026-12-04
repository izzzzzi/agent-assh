package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/izzzzzi/agent-assh/internal/audit"
	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/izzzzzi/agent-assh/internal/transport"
	"github.com/spf13/cobra"
)

func TestTransferSyncDeleteRefusesCriticalPath(t *testing.T) {
	isolateSafetyPolicy(t)
	got := executeTransferJSONError(t, []string{
		"transfer", "sync", "--host", "example.com", "--direction", "push",
		"--delete", "--source", "./dist", "--dest", "/etc",
	})
	if got["error"] != "dangerous_command_requires_confirmation" {
		t.Fatalf("unexpected response: %#v", got)
	}
	if message, _ := got["message"].(string); !strings.Contains(message, "sync_delete_critical_path") {
		t.Fatalf("message should name the rule: %#v", got)
	}
}

func TestTransferSyncDeleteAllowsApplicationPath(t *testing.T) {
	isolateSafetyPolicy(t)
	// /opt/app must pass the safety gate; the command then fails only because
	// there is no real rsync target, never with the safety error.
	var out strings.Builder
	cmd := NewRootCommand()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{
		"transfer", "sync", "--host", "nonexistent.invalid", "--direction", "push",
		"--delete", "--source", "./dist", "--dest", "/opt/app", "--timeout", "1",
	})
	_ = cmd.Execute()
	if strings.Contains(out.String(), "dangerous_command_requires_confirmation") {
		t.Fatalf("--delete into /opt/app must pass validation: %q", out.String())
	}
}

func TestExecAsyncUsesBoundedLaunchTimeout(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	captured := captureSSHCommand(t, func() {
		executeSessionJSON(t, []string{"session", "exec-async", "--sid", "abcdef12", "--", "sleep", "1"})
	})
	if captured.TimeoutSecond != 30 {
		t.Fatalf("exec-async launch timeout = %d, want 30", captured.TimeoutSecond)
	}
}

func TestExecAsyncDoesNotConsumeSeq(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	stubSSHSuccess(t)
	executeSessionJSON(t, []string{"session", "exec-async", "--sid", "abcdef12", "--", "sleep", "1"})
	entry, err := session.LoadRegistry(stateBaseDir(), "abcdef12")
	if err != nil {
		t.Fatalf("LoadRegistry() error = %v", err)
	}
	if entry.Seq != 0 {
		t.Fatalf("exec-async consumed seq %d, want 0", entry.Seq)
	}
}

func TestExecAsyncWritesAuditEvent(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	stubSSHSuccess(t)
	executeSessionJSON(t, []string{"session", "exec-async", "--sid", "abcdef12", "--", "sleep", "1"})
	events, err := audit.Read(filepath.Join(stateBaseDir(), "audit", "audit.jsonl"), audit.Filter{})
	if err != nil {
		t.Fatalf("audit.Read() error = %v", err)
	}
	for _, event := range events {
		if event.Action == "session_exec_async" && event.SID == "abcdef12" {
			return
		}
	}
	t.Fatalf("no session_exec_async audit event: %#v", events)
}

func TestExecAsyncRemoteCommandEnforcesTimeout(t *testing.T) {
	cmd := execAsyncRemoteCommand("abcdef12", "assh_abcdef12", "job_1", "ls", 120)
	if !strings.Contains(cmd, "command -v timeout >/dev/null 2>&1; then timeout 120 sh ") {
		t.Fatalf("timeout wrapper missing: %s", cmd)
	}
	plain := execAsyncRemoteCommand("abcdef12", "assh_abcdef12", "job_1", "ls", 0)
	if strings.Contains(plain, "timeout 0") {
		t.Fatalf("non-positive timeout must not produce timeout 0: %s", plain)
	}
}

func stubSSHSuccess(t *testing.T) {
	t.Helper()
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(context.Context, transport.SSHCommand, string) transport.Result {
		return transport.Result{ExitCode: 0}
	}
}

// prepareStdinForTest drives prepareSessionStdin with a faked pipe and a
// successful upload, returning the cleanup and the number of remote rm calls.
func prepareStdinForTest(t *testing.T) (func(bool), func() int) {
	t.Helper()
	writeTestSessionRegistry(t, "abcdef12")

	oldPiped := stdinIsPiped
	t.Cleanup(func() { stdinIsPiped = oldPiped })
	stdinIsPiped = func() bool { return true }

	oldRunSCP := runSCP
	t.Cleanup(func() { runSCP = oldRunSCP })
	runSCP = func(context.Context, transport.SCPCommand, string, string, transport.SCPDirection) transport.Result {
		return transport.Result{ExitCode: 0}
	}

	remoteRMs := 0
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(_ context.Context, _ transport.SSHCommand, remoteCommand string) transport.Result {
		if strings.Contains(remoteCommand, "rm -f") {
			remoteRMs++
		}
		return transport.Result{ExitCode: 0}
	}

	entry, err := session.LoadRegistry(stateBaseDir(), "abcdef12")
	if err != nil {
		t.Fatalf("LoadRegistry() error = %v", err)
	}
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("payload"))
	opts := sessionExecOptions{stdin: true, timeout: 30}
	ssh := defaultSSHOptions()
	ssh.Host = "example.com"

	localPathBefore := ""
	remotePath, cleanup, err := prepareSessionStdin(context.Background(), cmd, opts, entry, ssh)
	if err != nil {
		t.Fatalf("prepareSessionStdin() error = %v", err)
	}
	if remotePath == "" {
		t.Fatalf("expected a remote stdin path")
	}
	_ = localPathBefore
	return cleanup, func() int { return remoteRMs }
}

func TestStdinCleanupRemovesRemoteFileOnSuccess(t *testing.T) {
	cleanup, remoteRMs := prepareStdinForTest(t)
	cleanup(false)
	if remoteRMs() != 1 {
		t.Fatalf("remote rm -f calls = %d, want 1 on normal completion", remoteRMs())
	}
}

func TestStdinCleanupKeepsRemoteFileOnTimeout(t *testing.T) {
	cleanup, remoteRMs := prepareStdinForTest(t)
	cleanup(true)
	if remoteRMs() != 0 {
		t.Fatalf("remote rm -f calls = %d, want 0 on timeout", remoteRMs())
	}
}

func TestSessionPSUnsupportedRemote(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(context.Context, transport.SSHCommand, string) transport.Result {
		return transport.Result{ExitCode: 0, Stdout: []byte("__ASSH_UNSUPPORTED__\n")}
	}
	got := executeSessionJSONError(t, []string{"session", "ps", "--sid", "abcdef12"})
	if got["error"] != "unsupported_remote" {
		t.Fatalf("unexpected response: %#v", got)
	}
}

func TestSessionPSNormalOutputStillWorks(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(context.Context, transport.SSHCommand, string) transport.Result {
		return transport.Result{ExitCode: 0, Stdout: []byte(`[{"pid":1}]` + "\n")}
	}
	got := executeSessionJSON(t, []string{"session", "ps", "--sid", "abcdef12"})
	if got["ok"] != true {
		t.Fatalf("unexpected response: %#v", got)
	}
}

func TestRemoteProcessListCommandProbesGNUSupport(t *testing.T) {
	cmd := remoteProcessListCommand("", 5)
	if !strings.Contains(cmd, "__ASSH_UNSUPPORTED__") {
		t.Fatalf("command lacks unsupported marker: %s", cmd)
	}
	if !strings.Contains(cmd, "ps -eo pid --sort=-%cpu >/dev/null 2>&1 || { echo") {
		t.Fatalf("command lacks ps capability probe: %s", cmd)
	}
}

func TestFleetExecPassesPort(t *testing.T) {
	isolateSafetyPolicy(t)
	var captured transport.SSHCommand
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(_ context.Context, command transport.SSHCommand, _ string) transport.Result {
		captured = command
		return transport.Result{ExitCode: 0}
	}
	executeSessionJSON(t, []string{
		"fleet", "exec", "-H", "a.example", "--port", "2222", "--", "uptime",
	})
	if captured.Port != 2222 {
		t.Fatalf("fleet exec port = %d, want 2222", captured.Port)
	}
}

func TestFleetExecHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ssh := defaultSSHOptions()
	ssh.User = "root"
	calls := 0
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(callCtx context.Context, _ transport.SSHCommand, _ string) transport.Result {
		calls++
		if callCtx.Err() == nil {
			t.Fatalf("expected canceled context inside runSSH")
		}
		return transport.Result{Err: callCtx.Err()}
	}
	results := runFleetExec(ctx, []string{"a.example"}, ssh, "uptime", 1)
	if len(results) != 1 {
		t.Fatalf("unexpected results: %#v", results)
	}
}

func TestFleetExecWritesAuditEvent(t *testing.T) {
	isolateSafetyPolicy(t)
	stubSSHSuccess(t)
	executeSessionJSON(t, []string{
		"fleet", "exec", "-H", "a.example", "-H", "b.example", "--", "uptime",
	})
	events, err := audit.Read(filepath.Join(stateBaseDir(), "audit", "audit.jsonl"), audit.Filter{})
	if err != nil {
		t.Fatalf("audit.Read() error = %v", err)
	}
	for _, event := range events {
		if event.Action == "fleet_exec" && event.Host == "a.example,b.example" {
			return
		}
	}
	t.Fatalf("no fleet_exec audit event: %#v", events)
}
