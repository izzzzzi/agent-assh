package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/izzzzzi/agent-assh/internal/session"
	"github.com/izzzzzi/agent-assh/internal/transport"
)

// transferSIDTestSID matches remote.SafeSID: lowercase hex, 8-32 chars.
const transferSIDTestSID = "abcdef12"

// writeTransferSIDRegistry registers a session whose connection parameters all
// differ from the defaultSSHOptions values, so a test can tell entry-derived
// options apart from the built-in defaults.
func writeTransferSIDRegistry(t *testing.T) {
	t.Helper()
	t.Setenv("ASSH_STATE_DIR", t.TempDir())
	entry := session.RegistryEntry{
		SID:           transferSIDTestSID,
		Label:         "sid-target",
		Host:          "session.example.com",
		User:          "deploy",
		Port:          2222,
		Identity:      "/keys/session_key",
		Jump:          "bastion.example.com",
		HostKeyPolicy: "strict",
		ForcePTY:      true,
		TmuxName:      "assh_" + transferSIDTestSID,
		CreatedAt:     time.Now().UTC(),
		TTLSeconds:    3600,
	}
	if err := session.SaveRegistry(stateBaseDir(), entry); err != nil {
		t.Fatalf("SaveRegistry() error = %v", err)
	}
}

// captureTransferSCP stubs runSCP and returns the command it was called with.
func captureTransferSCP(t *testing.T, writeBack string) *transport.SCPCommand {
	t.Helper()
	oldRunSCP := runSCP
	t.Cleanup(func() { runSCP = oldRunSCP })
	captured := &transport.SCPCommand{}
	runSCP = func(_ context.Context, command transport.SCPCommand, src, dst string,
		direction transport.SCPDirection) transport.Result {
		*captured = command
		if writeBack != "" {
			if err := os.WriteFile(dst, []byte(writeBack), 0o600); err != nil {
				t.Fatalf("WriteFile() error = %v", err)
			}
		}
		return transport.Result{ExitCode: 0}
	}
	return captured
}

func assertSCPCommandMatchesEntry(t *testing.T, command transport.SCPCommand) {
	t.Helper()
	if command.Host != "session.example.com" || command.User != "deploy" || command.Port != 2222 {
		t.Fatalf("command=%#v, want host/user/port from the registry entry", command)
	}
	if command.Identity != "/keys/session_key" || command.Jump != "bastion.example.com" {
		t.Fatalf("command=%#v, want identity/jump from the registry entry", command)
	}
	if command.HostKeyPolicy != "strict" {
		t.Fatalf("command.HostKeyPolicy=%q, want strict from the registry entry", command.HostKeyPolicy)
	}
}

func TestTransferPutSIDUsesSessionEntry(t *testing.T) {
	writeTransferSIDRegistry(t)
	source := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(source, []byte("hello"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	captured := captureTransferSCP(t, "")
	stubSuccessfulMkdir(t)

	got := executeTransferJSON(t, []string{
		"transfer", "put", "--sid", transferSIDTestSID, source, "/tmp/remote.txt",
	})

	if got["ok"] != true || got["host"] != "session.example.com" || got["user"] != "deploy" {
		t.Fatalf("unexpected response: %#v", got)
	}
	assertSCPCommandMatchesEntry(t, *captured)
}

func TestTransferGetSIDUsesSessionEntry(t *testing.T) {
	writeTransferSIDRegistry(t)
	destination := filepath.Join(t.TempDir(), "downloaded.txt")
	captured := captureTransferSCP(t, "downloaded")

	got := executeTransferJSON(t, []string{
		"transfer", "get", "--sid", transferSIDTestSID, "/var/log/app.log", destination,
	})

	if got["ok"] != true || got["host"] != "session.example.com" || got["user"] != "deploy" {
		t.Fatalf("unexpected response: %#v", got)
	}
	assertSCPCommandMatchesEntry(t, *captured)
}

func TestTransferSIDExplicitHostOverridesEntry(t *testing.T) {
	writeTransferSIDRegistry(t)
	source := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(source, []byte("hello"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	captured := captureTransferSCP(t, "")
	stubSuccessfulMkdir(t)

	got := executeTransferJSON(t, []string{
		"transfer", "put", "--sid", transferSIDTestSID, "--host", "override.example.com",
		source, "/tmp/remote.txt",
	})

	if got["ok"] != true || got["host"] != "override.example.com" {
		t.Fatalf("unexpected response: %#v", got)
	}
	if captured.Host != "override.example.com" {
		t.Fatalf("command.Host=%q, want the explicit --host to win over the entry", captured.Host)
	}
	// The other connection parameters still come from the registry entry.
	if captured.User != "deploy" || captured.Port != 2222 || captured.Jump != "bastion.example.com" {
		t.Fatalf("command=%#v, want user/port/jump from the registry entry", *captured)
	}
}

func TestTransferMkdirSIDUsesSessionEntry(t *testing.T) {
	writeTransferSIDRegistry(t)
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	var command transport.SSHCommand
	runSSH = func(_ context.Context, sshCommand transport.SSHCommand, _ string) transport.Result {
		command = sshCommand
		return transport.Result{ExitCode: 0}
	}

	got := executeTransferJSON(t, []string{
		"transfer", "mkdir", "--sid", transferSIDTestSID, "--path", "/opt/app",
	})

	if got["ok"] != true || got["host"] != "session.example.com" || got["user"] != "deploy" {
		t.Fatalf("unexpected response: %#v", got)
	}
	if command.Host != "session.example.com" || command.User != "deploy" || command.Port != 2222 {
		t.Fatalf("command=%#v, want host/user/port from the registry entry", command)
	}
	if command.Jump != "bastion.example.com" {
		t.Fatalf("command.Jump=%q, want bastion.example.com from the registry entry", command.Jump)
	}
	if command.HostKeyPolicy != "strict" {
		t.Fatalf("command.HostKeyPolicy=%q, want strict from the registry entry", command.HostKeyPolicy)
	}
	if !command.ForcePTY {
		t.Fatalf("command.ForcePTY=false, want true from the registry entry")
	}
	if command.Identity != "/keys/session_key" {
		t.Fatalf("command.Identity=%q, want /keys/session_key from the registry entry", command.Identity)
	}
}

func TestTransferSIDInvalidFormatIsInvalidArgs(t *testing.T) {
	t.Setenv("ASSH_STATE_DIR", t.TempDir())

	got := executeTransferJSONError(t, []string{
		"transfer", "mkdir", "--sid", "not-a-valid-sid", "--path", "/opt/app",
	})

	if got["error"] != "invalid_args" || got["message"] != "--sid must be a valid session id" {
		t.Fatalf("unexpected response: %#v", got)
	}
}

func TestTransferSIDUnknownSessionIsSessionNotFound(t *testing.T) {
	t.Setenv("ASSH_STATE_DIR", t.TempDir())

	got := executeTransferJSONError(t, []string{
		"transfer", "mkdir", "--sid", transferSIDTestSID, "--path", "/opt/app",
	})

	if got["error"] != "session_not_found" {
		t.Fatalf("unexpected response: %#v", got)
	}
}
