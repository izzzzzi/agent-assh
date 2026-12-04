package safety

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMatchProfileReadonly(t *testing.T) {
	p := &Profiles{
		Profile: map[string]Profile{
			"readonly": {Allow: []string{"journalctl *", "tail *", "df -h", "cat *", "systemctl status *"}},
		},
	}
	tests := []struct {
		cmd  string
		want bool // true = dangerous (blocked)
	}{
		{"journalctl -u nginx", false},
		{"df -h", false},
		{"tail -f /var/log/syslog", false},
		{"apt install nginx", true},
		{"cat /etc/passwd", false},
		{"systemctl status docker", false},
	}
	for _, tc := range tests {
		r := p.Match("readonly", tc.cmd)
		if r.Dangerous != tc.want {
			t.Errorf("Match(readonly, %q): got dangerous=%v, want %v (msg: %s)", tc.cmd, r.Dangerous, tc.want, r.Message)
		}
	}
}

func TestMatchAdmin(t *testing.T) {
	p := &Profiles{
		Profile: map[string]Profile{"admin": {Allow: []string{"*"}}},
	}
	for _, cmd := range []string{"rm -rf /", "apt install nginx", "anything at all", "reboot"} {
		r := p.Match("admin", cmd)
		if r.Dangerous {
			t.Errorf("Match(admin, %q): got dangerous=true, want false", cmd)
		}
	}
}

func TestMatchMissingProfile(t *testing.T) {
	p := &Profiles{}
	r := p.Match("nonexistent", "anything")
	if !r.Dangerous {
		t.Error("expected dangerous for missing profile")
	}
	if r.Rule != "profile:not_found" {
		t.Errorf("expected rule 'profile:not_found', got %q", r.Rule)
	}
}

func TestMatchEmptyCommand(t *testing.T) {
	p := &Profiles{
		Profile: map[string]Profile{"test": {Allow: []string{"*"}}},
	}
	r := p.Match("test", "")
	if !r.Dangerous {
		t.Error("expected dangerous for empty command")
	}
	r = p.Match("test", "   ")
	if !r.Dangerous {
		t.Error("expected dangerous for whitespace-only command")
	}
}

func TestMatchWildcardArgs(t *testing.T) {
	p := &Profiles{
		Profile: map[string]Profile{
			"test": {Allow: []string{"docker logs *", "cat /var/log/*"}},
		},
	}
	// docker logs with any args
	if r := p.Match("test", "docker logs myapp"); r.Dangerous {
		t.Errorf("expected allowed, got: %s", r.Message)
	}
	if r := p.Match("test", "docker logs -f --tail 100 web"); r.Dangerous {
		t.Errorf("expected allowed, got: %s", r.Message)
	}
	// cat with /var/log/ prefix
	if r := p.Match("test", "cat /var/log/syslog"); r.Dangerous {
		t.Errorf("expected allowed, got: %s", r.Message)
	}
	// not allowed
	if r := p.Match("test", "cat /etc/passwd"); !r.Dangerous {
		t.Error("expected blocked for /etc/ file")
	}
	if r := p.Match("test", "docker restart myapp"); !r.Dangerous {
		t.Error("expected blocked for docker restart")
	}
}

func TestMatchProfileCompoundCommands(t *testing.T) {
	p := &Profiles{
		Profile: map[string]Profile{
			"readonly": {Allow: []string{"journalctl *", "cat *", "grep *", "df -h", "ls *"}},
		},
	}
	tests := []struct {
		cmd  string
		want bool // whether the command must be blocked
	}{
		{"cat /etc/hostname; touch /tmp/x", true},
		{"cat /etc/hostname && reboot", true},
		{"cat /etc/hostname\nreboot", true},
		{"cat /etc/hostname | sh", true},
		{"cat /etc/hostname & reboot", true},
		{"cat $(touch /tmp/x)", true},
		{"cat \"$(touch /tmp/x)\"", true},
		{"cat `touch /tmp/x`", true},
		{"cat /etc/hostname > /etc/motd", true},
		{"cat /etc/hostname >> /tmp/x", true},
		{"grep 'a\\'; touch /tmp/x; echo ''", true},
		{"cat <(touch /tmp/x)", true},
		{"grep 'a\\' /var/log/syslog", false},
		{"grep '<(x)' /var/log/syslog", false},
		{"cat /var/log/syslog | grep error", false},
		{"journalctl -u nginx 2>&1", false},
		{"df -h 2>/dev/null", false},
		{"ls -la /var/log >/dev/null 2>&1", false},
		{"grep 'a; b' /var/log/syslog", false},
		{"grep '$(x)' /var/log/syslog", false},
		{"{ cat /etc/hostname; ls /tmp; }", false},
		{"{ touch /tmp/x; cat /etc/hostname; }", true},
	}
	for _, tc := range tests {
		r := p.Match("readonly", tc.cmd)
		if r.Dangerous != tc.want {
			t.Errorf("Match(readonly, %q): got blocked=%v, want %v (msg: %s)", tc.cmd, r.Dangerous, tc.want, r.Message)
		}
	}
}

func TestDefaultProfilePathRespectsXDGConfigHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg-test")
	if got := DefaultProfilePath(); got != filepath.Join("/tmp/xdg-test", "assh", "profiles.json") {
		t.Fatalf("DefaultProfilePath()=%q want XDG-based path", got)
	}
}

func TestDefaultProfilePathWithoutXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home directory")
	}
	want := filepath.Join(home, ".config", "assh", "profiles.json")
	if got := DefaultProfilePath(); got != want {
		t.Fatalf("DefaultProfilePath()=%q want %q", got, want)
	}
}

func writeProfilesFile(t *testing.T, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(`{"profile":{"ops":{"allow":["ls"]}}}`), mode); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("Chmod() error = %v", err)
	}
	return path
}

func TestLoadProfilesAcceptsSecureFile(t *testing.T) {
	profs, err := LoadProfiles(writeProfilesFile(t, 0o600))
	if err != nil {
		t.Fatalf("LoadProfiles() error = %v", err)
	}
	if profs == nil || len(profs.Profile) != 1 {
		t.Fatalf("unexpected profiles: %#v", profs)
	}
}

func TestLoadProfilesRejectsGroupReadableFile(t *testing.T) {
	if _, err := LoadProfiles(writeProfilesFile(t, 0o644)); err == nil {
		t.Fatalf("LoadProfiles() accepted 0644 file")
	}
}

func TestLoadProfilesRejectsSymlink(t *testing.T) {
	target := writeProfilesFile(t, 0o600)
	link := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}
	if _, err := LoadProfiles(link); err == nil {
		t.Fatalf("LoadProfiles() accepted symlink")
	}
}

func TestLoadProfilesRejectsDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	if _, err := LoadProfiles(dir); err == nil {
		t.Fatalf("LoadProfiles() accepted directory")
	}
}

func TestWildcardMatchEdgeCases(t *testing.T) {
	for _, test := range []struct {
		pattern string
		s       string
		want    bool
	}{
		{"ab*bc", "abc", false},
		{"ab*bc", "abbc", true},
		{"ab*bc", "abxbc", true},
		{"*foo*", "xxfooyy", true},
		{"*foo*", "xxbaryy", false},
		{"a*b*c", "axbyc", true},
		{"a*b*c", "abc", true},
		{"a*b*c", "axby", false},
		{"*", "anything", true},
		{"*", "", true},
		{"abc", "abc", true},
		{"abc", "abd", false},
		{"a*", "a", true},
		{"*c", "c", true},
	} {
		if got := wildcardMatch(test.pattern, test.s); got != test.want {
			t.Fatalf("wildcardMatch(%q, %q)=%v want %v", test.pattern, test.s, got, test.want)
		}
	}
}
