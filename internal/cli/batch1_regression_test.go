package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/izzzzzi/agent-assh/internal/transport"
)

// writeJumpSessionRegistry stores a registry entry with a jump host, non-default
// port, identity and ForcePTY so tests can assert they are propagated.
func writeJumpSessionRegistry(t *testing.T, sid string) {
	t.Helper()
	t.Setenv("ASSH_STATE_DIR", t.TempDir())
	entry := session.RegistryEntry{
		SID:           sid,
		Label:         "deploy",
		Host:          "example.com",
		User:          "root",
		Port:          2222,
		Identity:      "/keys/deploy",
		Jump:          "bastion.example.com",
		HostKeyPolicy: "accept-new",
		ForcePTY:      true,
		TmuxName:      "assh_" + sid,
		CreatedAt:     time.Now().UTC(),
		TTLSeconds:    3600,
	}
	if err := session.SaveRegistry(stateBaseDir(), entry); err != nil {
		t.Fatalf("SaveRegistry() error = %v", err)
	}
}

// captureSSHCommand stubs runSSH and returns the captured SSH command after fn runs.
func captureSSHCommand(t *testing.T, fn func()) transport.SSHCommand {
	t.Helper()
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	var captured transport.SSHCommand
	runSSH = func(_ context.Context, command transport.SSHCommand, remoteCmd string) transport.Result {
		captured = command
		if strings.Contains(remoteCmd, jobStateMarker) {
			return transport.Result{Stdout: []byte(jobStateMarker + "running\n")}
		}
		return transport.Result{ExitCode: 0, Stdout: []byte("{\"ok\":true}\n")}
	}
	fn()
	return captured
}

func TestSessionJobStatusPropagatesEntryJump(t *testing.T) {
	writeJumpSessionRegistry(t, "abcdef12")
	captured := captureSSHCommand(t, func() {
		executeSessionJSON(t, []string{"session", "job-status", "--sid", "abcdef12", "--job-id", "01234567"})
	})
	if captured.Jump != "bastion.example.com" {
		t.Fatalf("job-status did not propagate entry.Jump: %#v", captured)
	}
	if !captured.ForcePTY {
		t.Fatalf("job-status did not propagate entry.ForcePTY: %#v", captured)
	}
}

func TestSessionJobCancelPropagatesEntryJump(t *testing.T) {
	writeJumpSessionRegistry(t, "abcdef12")
	captured := captureSSHCommand(t, func() {
		executeSessionJSON(t, []string{"session", "job-cancel", "--sid", "abcdef12", "--job-id", "01234567"})
	})
	if captured.Jump != "bastion.example.com" {
		t.Fatalf("job-cancel did not propagate entry.Jump: %#v", captured)
	}
}

func TestSessionProcessListPropagatesEntryJump(t *testing.T) {
	writeJumpSessionRegistry(t, "abcdef12")
	captured := captureSSHCommand(t, func() {
		executeSessionJSON(t, []string{"session", "ps", "--sid", "abcdef12"})
	})
	if captured.Jump != "bastion.example.com" {
		t.Fatalf("ps did not propagate entry.Jump: %#v", captured)
	}
}

func TestSessionProcessKillPropagatesEntryJump(t *testing.T) {
	writeJumpSessionRegistry(t, "abcdef12")
	captured := captureSSHCommand(t, func() {
		executeSessionJSON(t, []string{"session", "kill", "--sid", "abcdef12", "--pid", "123"})
	})
	if captured.Jump != "bastion.example.com" {
		t.Fatalf("kill did not propagate entry.Jump: %#v", captured)
	}
}

func TestSessionServicePropagatesEntryJump(t *testing.T) {
	writeJumpSessionRegistry(t, "abcdef12")
	captured := captureSSHCommand(t, func() {
		executeSessionJSON(t, []string{"session", "service", "--sid", "abcdef12", "--service", "nginx"})
	})
	if captured.Jump != "bastion.example.com" {
		t.Fatalf("service did not propagate entry.Jump: %#v", captured)
	}
}

func TestSessionOpenSavesForcePTY(t *testing.T) {
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	runSSH = func(context.Context, transport.SSHCommand, string) transport.Result {
		return transport.Result{ExitCode: 0}
	}
	t.Setenv("ASSH_STATE_DIR", t.TempDir())

	got := executeSessionJSON(t, []string{"session", "open", "--host", "example.com", "--force-pty"})
	if got["ok"] != true {
		t.Fatalf("unexpected response: %#v", got)
	}
	entry, err := session.LoadRegistry(stateBaseDir(), got["sid"].(string))
	if err != nil {
		t.Fatalf("LoadRegistry() error = %v", err)
	}
	if !entry.ForcePTY {
		t.Fatalf("session open did not persist ForcePTY: %#v", entry)
	}
}

func TestSessionGCExecuteUsesForcePTY(t *testing.T) {
	writeJumpSessionRegistry(t, "abcdef12")
	// Expire the entry so gc picks it up with the default filter.
	entry, err := session.LoadRegistry(stateBaseDir(), "abcdef12")
	if err != nil {
		t.Fatalf("LoadRegistry() error = %v", err)
	}
	entry.CreatedAt = time.Now().UTC().Add(-2 * time.Hour)
	if err := session.SaveRegistry(stateBaseDir(), entry); err != nil {
		t.Fatalf("SaveRegistry() error = %v", err)
	}

	captured := captureSSHCommand(t, func() {
		executeSessionJSON(t, []string{"session", "gc", "--execute"})
	})
	if !captured.ForcePTY {
		t.Fatalf("gc --execute did not propagate entry.ForcePTY: %#v", captured)
	}
	if captured.Jump != "bastion.example.com" {
		t.Fatalf("gc --execute did not propagate entry.Jump: %#v", captured)
	}
}

func TestSessionWatchIncludesPortIdentityJump(t *testing.T) {
	writeJumpSessionRegistry(t, "abcdef12")
	got := executeSessionJSON(t, []string{"session", "watch", "--sid", "abcdef12"})
	attach, _ := got["attach_cmd"].(string)
	for _, want := range []string{"-p 2222", "-i '/keys/deploy'", "-J 'bastion.example.com'"} {
		if !strings.Contains(attach, want) {
			t.Fatalf("attach_cmd %q missing %q", attach, want)
		}
	}
}

func TestSessionWatchOmitsDefaultPort(t *testing.T) {
	writeTestSessionRegistry(t, "abcdef12")
	got := executeSessionJSON(t, []string{"session", "watch", "--sid", "abcdef12"})
	attach, _ := got["attach_cmd"].(string)
	if strings.Contains(attach, "-p ") || strings.Contains(attach, "-i ") || strings.Contains(attach, "-J ") {
		t.Fatalf("attach_cmd should omit default connection options: %q", attach)
	}
}
