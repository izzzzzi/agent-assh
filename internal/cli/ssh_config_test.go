package cli

import "testing"

func existsNone(string) bool { return false }

func TestParseSSHConfigOutputPicksFirstExistingIdentityFile(t *testing.T) {
	output := "user deploy\nhostname 203.0.113.10\nport 22\n" +
		"identityfile /home/alice/.ssh/id_rsa\nidentityfile /home/alice/.ssh/id_ed25519\n"
	entry, ok := parseSSHConfigOutput("web", "/home/alice", output, func(path string) bool {
		return path == "/home/alice/.ssh/id_rsa"
	})
	if !ok {
		t.Fatalf("expected entry to resolve")
	}
	if entry.IdentityFile != "/home/alice/.ssh/id_rsa" {
		t.Fatalf("IdentityFile=%q want first existing key", entry.IdentityFile)
	}
}

func TestParseSSHConfigOutputSkipsMissingFirstKey(t *testing.T) {
	output := "user deploy\nhostname 203.0.113.10\n" +
		"identityfile /home/alice/.ssh/id_rsa\nidentityfile /home/alice/.ssh/id_ed25519\n"
	entry, ok := parseSSHConfigOutput("web", "/home/alice", output, func(path string) bool {
		return path == "/home/alice/.ssh/id_ed25519"
	})
	if !ok {
		t.Fatalf("expected entry to resolve")
	}
	if entry.IdentityFile != "/home/alice/.ssh/id_ed25519" {
		t.Fatalf("IdentityFile=%q want second key when first is missing", entry.IdentityFile)
	}
}

func TestParseSSHConfigOutputFallsBackToFirstKeyWhenNoneExist(t *testing.T) {
	output := "hostname 203.0.113.10\n" +
		"identityfile /home/alice/.ssh/id_rsa\nidentityfile /home/alice/.ssh/id_ed25519\n"
	entry, ok := parseSSHConfigOutput("web", "/home/alice", output, existsNone)
	if !ok {
		t.Fatalf("expected entry to resolve")
	}
	if entry.IdentityFile != "/home/alice/.ssh/id_rsa" {
		t.Fatalf("IdentityFile=%q want first configured key as fallback", entry.IdentityFile)
	}
}

func TestParseSSHConfigOutputIgnoresProxyJumpNone(t *testing.T) {
	output := "hostname 203.0.113.10\nproxyjump none\n"
	entry, ok := parseSSHConfigOutput("web", "/home/alice", output, existsNone)
	if !ok {
		t.Fatalf("expected entry to resolve")
	}
	if entry.ProxyJump != "" {
		t.Fatalf("ProxyJump=%q want empty for proxyjump none", entry.ProxyJump)
	}
}

func TestParseSSHConfigOutputKeepsProxyJump(t *testing.T) {
	output := "hostname 203.0.113.10\nproxyjump bastion.example.com\n"
	entry, ok := parseSSHConfigOutput("web", "/home/alice", output, existsNone)
	if !ok {
		t.Fatalf("expected entry to resolve")
	}
	if entry.ProxyJump != "bastion.example.com" {
		t.Fatalf("ProxyJump=%q want bastion.example.com", entry.ProxyJump)
	}
}

func TestParseSSHConfigOutputOmitsDefaultPort(t *testing.T) {
	output := "hostname 203.0.113.10\nport 22\n"
	entry, ok := parseSSHConfigOutput("web", "/home/alice", output, existsNone)
	if !ok {
		t.Fatalf("expected entry to resolve")
	}
	if entry.Port != "" {
		t.Fatalf("Port=%q want empty for default port 22", entry.Port)
	}
}

func TestParseSSHConfigOutputExpandsTilde(t *testing.T) {
	output := "hostname 203.0.113.10\nidentityfile ~/.ssh/id_rsa\n"
	entry, ok := parseSSHConfigOutput("web", "/home/alice", output, existsNone)
	if !ok {
		t.Fatalf("expected entry to resolve")
	}
	if entry.IdentityFile != "/home/alice/.ssh/id_rsa" {
		t.Fatalf("IdentityFile=%q want tilde expanded", entry.IdentityFile)
	}
}

func TestParseSSHConfigOutputNonDefaultPort(t *testing.T) {
	output := "hostname 203.0.113.10\nport 2222\n"
	entry, ok := parseSSHConfigOutput("web", "/home/alice", output, existsNone)
	if !ok {
		t.Fatalf("expected entry to resolve")
	}
	if entry.Port != "2222" {
		t.Fatalf("Port=%q want 2222", entry.Port)
	}
	if entry.Host != "203.0.113.10" {
		t.Fatalf("Host=%q want resolved hostname", entry.Host)
	}
}
