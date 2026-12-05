package session

import (
	"strings"
	"testing"
)

// The installer runs as whatever user connected — often root on slim hosts
// and containers that ship without sudo at all. Prefixing sudo unconditionally
// makes tmux installation impossible there ("sudo: not found"), so root must
// install directly and sudo may only enter the command line for non-root users.
func TestInstallTmuxRemoteCommandSudoOnlyForNonRoot(t *testing.T) {
	cmd := InstallTmuxRemoteCommand()

	if !strings.Contains(cmd, `id -u`) {
		t.Fatalf("installer does not branch on the effective uid: %s", cmd)
	}
	if !strings.Contains(cmd, "command -v sudo") {
		t.Fatalf("installer does not probe for sudo before using it: %s", cmd)
	}
	if !strings.Contains(cmd, "tmux_install_failed") {
		t.Fatalf("installer lost the stable failure marker: %s", cmd)
	}
	for _, pm := range []string{"apt", "dnf", "yum", "apk", "pacman"} {
		if !strings.Contains(cmd, "$SUDO "+pm) {
			t.Fatalf("%s branch does not go through the conditional $SUDO: %s", pm, cmd)
		}
	}
	// brew refuses to run as root, so its branch keeps running sudo-free.
	if strings.Contains(cmd, "$SUDO brew") {
		t.Fatalf("brew branch must stay sudo-free: %s", cmd)
	}
}
