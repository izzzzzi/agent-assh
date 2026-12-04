package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/izzzzzi/agent-assh/internal/transport"
)

// isolateSafetyPolicy points the safety policy lookup at an empty XDG config
// dir so the developer's real ~/.config/assh/safety.rules cannot leak into tests.
func isolateSafetyPolicy(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("ASSH_STATE_DIR", t.TempDir())
	return dir
}

func writeSafetyRules(t *testing.T, xdg string, content string, mode os.FileMode) {
	t.Helper()
	dir := filepath.Join(xdg, "assh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	path := filepath.Join(dir, "safety.rules")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("Chmod() error = %v", err)
	}
}

func TestTransferRmRecursiveRefusesUserDataPaths(t *testing.T) {
	isolateSafetyPolicy(t)
	for _, path := range []string{"/home/alice", "/opt/app"} {
		got := executeTransferJSONError(t, []string{
			"transfer", "rm", "--host", "example.com", "--path", path, "--recursive",
		})
		if got["error"] != "dangerous_command_requires_confirmation" {
			t.Fatalf("%s: unexpected response: %#v", path, got)
		}
		if message, _ := got["message"].(string); !strings.Contains(message, "rm_recursive") {
			t.Fatalf("%s: message should name rm_recursive: %#v", path, got)
		}
	}
}

func TestTransferRmFailsClosedOnInvalidPolicyPermissions(t *testing.T) {
	xdg := isolateSafetyPolicy(t)
	writeSafetyRules(t, xdg, "", 0o644)

	got := executeTransferJSONError(t, []string{
		"transfer", "rm", "--host", "example.com", "--path", "/tmp/foo",
	})
	if got["error"] != "safety_policy_invalid" {
		t.Fatalf("unexpected response: %#v", got)
	}
}

func TestTransferRmPolicyDenyBlocksEvenSafePath(t *testing.T) {
	xdg := isolateSafetyPolicy(t)
	writeSafetyRules(t, xdg, "rm\n", 0o600)

	got := executeTransferJSONError(t, []string{
		"transfer", "rm", "--host", "example.com", "--path", "/tmp/foo",
	})
	if got["error"] != "dangerous_command_requires_confirmation" {
		t.Fatalf("unexpected response: %#v", got)
	}
}

// captureTransferRemoteCommand runs a transfer command with a stubbed runSSH
// and returns the exact remote command string it would have executed.
func captureTransferRemoteCommand(t *testing.T, args []string) string {
	t.Helper()
	isolateSafetyPolicy(t)
	oldRunSSH := runSSH
	t.Cleanup(func() { runSSH = oldRunSSH })
	var remoteCommand string
	runSSH = func(_ context.Context, _ transport.SSHCommand, cmd string) transport.Result {
		remoteCommand = cmd
		return transport.Result{ExitCode: 0}
	}
	executeSessionJSON(t, args)
	return remoteCommand
}

func TestTransferRmCommandUsesDoubleDash(t *testing.T) {
	got := captureTransferRemoteCommand(t, []string{
		"transfer", "rm", "--host", "example.com", "--path", "/tmp/x",
	})
	if got != "rm -- '/tmp/x'" {
		t.Fatalf("unexpected remote command: %q", got)
	}
}

func TestTransferMvCommandUsesDoubleDash(t *testing.T) {
	got := captureTransferRemoteCommand(t, []string{
		"transfer", "mv", "--host", "example.com", "--source", "/tmp/a", "--dest", "/tmp/b",
	})
	if got != "mv -- '/tmp/a' '/tmp/b'" {
		t.Fatalf("unexpected remote command: %q", got)
	}
}

func TestTransferMkdirCommandUsesDoubleDash(t *testing.T) {
	got := captureTransferRemoteCommand(t, []string{
		"transfer", "mkdir", "--host", "example.com", "--path", "/tmp/x",
	})
	if got != "mkdir -p -- '/tmp/x'" {
		t.Fatalf("unexpected remote command: %q", got)
	}
}

func TestTransferMkdirDashPathNotParsedAsFlag(t *testing.T) {
	got := captureTransferRemoteCommand(t, []string{
		"transfer", "mkdir", "--host", "example.com", "--path=-pwned",
	})
	if got != "mkdir -p -- '-pwned'" {
		t.Fatalf("unexpected remote command: %q", got)
	}
}

func TestTransferRmRecursiveAllowsScratchPaths(t *testing.T) {
	for _, path := range []string{"/tmp/old", "/tmp/build artifacts", "scratch", "~/old-build"} {
		got := captureTransferRemoteCommand(t, []string{
			"transfer", "rm", "--host", "example.com", "--path", path, "--recursive",
		})
		want := "rm -rf -- " + shellRemotePath(path)
		if got != want {
			t.Fatalf("%s: unexpected remote command: %q, want %q", path, got, want)
		}
	}
}

func TestTransferRmRecursiveRefusesCriticalPaths(t *testing.T) {
	isolateSafetyPolicy(t)
	for _, path := range []string{"/", "/etc", "/var/lib", "/home", "/home/alice", "/opt/app", "/srv/data", "/root"} {
		got := executeTransferJSONError(t, []string{
			"transfer", "rm", "--host", "example.com", "--path", path, "--recursive",
		})
		if got["error"] != "dangerous_command_requires_confirmation" {
			t.Fatalf("%s: unexpected response: %#v", path, got)
		}
	}
}

func TestTransferRmRecursivePolicyDenyStillBlocksScratchPath(t *testing.T) {
	xdg := isolateSafetyPolicy(t)
	writeSafetyRules(t, xdg, "rm\n", 0o600)

	got := executeTransferJSONError(t, []string{
		"transfer", "rm", "--host", "example.com", "--path", "/tmp/foo", "--recursive",
	})
	if got["error"] != "dangerous_command_requires_confirmation" {
		t.Fatalf("unexpected response: %#v", got)
	}
	if rule, _ := got["message"].(string); !strings.Contains(rule, "policy_deny") {
		t.Fatalf("message should name the policy rule: %#v", got)
	}
}
