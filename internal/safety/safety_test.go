package safety

import "testing"

// dangerousCommandCases is the table of (command, expected rule) pairs that the
// safety classifier must flag. Kept at package level so the test runner stays
// under the funlen limit and the cases read as a flat list.
var dangerousCommandCases = []struct {
	name    string
	command string
	rule    string
}{
	{name: "rm recursive", command: "rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "path rm recursive", command: "/bin/rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "rm quoted recursive option", command: `rm "-rf" /tmp/build`, rule: "rm_recursive"},
	{name: "sudo rm recursive", command: "sudo rm -rf /var/www", rule: "rm_recursive"},
	{name: "sudo option rm recursive", command: "sudo -n rm -rf /var/www", rule: "rm_recursive"},
	{name: "sudo user rm recursive", command: "sudo -u root rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "sudo long user rm recursive", command: "sudo --user root rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "sudo group rm recursive", command: "sudo -g wheel rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "sudo directory rm recursive", command: "sudo -D /tmp rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "sudo command timeout rm recursive", command: "sudo -T 5 rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "sudo close from rm recursive", command: "sudo -C 3 rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "sudo chroot rm recursive", command: "sudo -R / rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "sudo separator rm recursive", command: "sudo -- rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "env assignment rm recursive", command: "VAR=x rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "quoted env assignment rm recursive", command: "VAR='x y' rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "env rm recursive", command: "env rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "env split string rm recursive", command: "env -S 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{name: "env long split string find delete", command: "env --split-string='find /tmp -delete'", rule: "find_delete"},
	{name: "assignment env split string rm recursive", command: "VAR=x env -S 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{name: "sudo env split string rm recursive", command: "sudo env -S 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{
		name:    "command env split string find delete",
		command: "command env --split-string='find /tmp -delete'",
		rule:    "find_delete",
	},
	{name: "dollar command substitution rm recursive", command: "echo $(rm -rf /tmp/build)", rule: "rm_recursive"},
	{name: "backtick command substitution rm recursive", command: "echo `rm -rf /tmp/build`", rule: "rm_recursive"},
	{name: "bash c rm recursive", command: "bash -c 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{name: "bash combined c rm recursive", command: "bash -lc 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{name: "bash option operand rm recursive", command: "bash -o pipefail -c 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{name: "bash shopt option operand rm recursive",
		command: "bash -O extglob -c 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{name: "bash rcfile operand rm recursive",
		command: "bash --rcfile /dev/null -c 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{name: "bash init file operand rm recursive",
		command: "bash --init-file /dev/null -c 'rm -rf /tmp/build'", rule: "rm_recursive"},
	{name: "sh c find delete", command: "sh -c 'find /tmp -delete'", rule: "find_delete"},
	{name: "sh combined c find delete", command: "sh -ec 'find /tmp -delete'", rule: "find_delete"},
	{name: "sh option operand find delete", command: "sh -o pipefail -c 'find /tmp -delete'", rule: "find_delete"},
	{name: "brace group rm recursive", command: "{ rm -rf /tmp/build; }", rule: "rm_recursive"},
	{name: "subshell group rm recursive", command: "(rm -rf /tmp/build)", rule: "rm_recursive"},
	{name: "rm critical path", command: "rm /etc/passwd", rule: "rm_critical_path"},
	{name: "rm quoted critical path fragment", command: `rm /"etc"/passwd`, rule: "rm_critical_path"},
	{name: "rm home glob", command: "rm /home/*", rule: "rm_critical_path"},
	{name: "rm home user glob", command: "rm /home/alice/*.log", rule: "rm_critical_path"},
	{name: "rm opt glob", command: "rm /opt/app/*", rule: "rm_critical_path"},
	{name: "rm srv glob", command: "rm /srv/www/*", rule: "rm_critical_path"},
	{name: "rm root glob", command: "rm /root/.ssh/*", rule: "rm_critical_path"},
	{name: "sudo rm home glob", command: "sudo rm /home/*", rule: "rm_critical_path"},
	{name: "find delete", command: "find /tmp -type f -delete", rule: "find_delete"},
	{name: "path find delete", command: "/usr/bin/find /tmp -delete", rule: "find_delete"},
	{name: "find quoted delete", command: `find /tmp "-delete"`, rule: "find_delete"},
	{name: "mkfs", command: "mkfs.ext4 /dev/sdb", rule: "filesystem_wipe"},
	{name: "path mkfs", command: "/sbin/mkfs.ext4 /dev/sdb", rule: "filesystem_wipe"},
	{name: "wipefs", command: "wipefs -a /dev/sdb", rule: "filesystem_wipe"},
	{name: "shred", command: "shred -u /etc/passwd", rule: "filesystem_wipe"},
	{name: "dd device output", command: "dd if=/dev/zero of=/dev/sda bs=1M", rule: "dd_dangerous_output"},
	{name: "dd absolute output", command: "dd if=/tmp/input of=/etc/passwd", rule: "dd_dangerous_output"},
	{name: "dd quoted output fragment", command: `dd if=/tmp/x of=/"dev"/sda`, rule: "dd_dangerous_output"},
	{name: "truncate redirect", command: ": > /etc/passwd", rule: "dangerous_redirect"},
	{name: "truncate redirect without space", command: ": >/etc/passwd", rule: "dangerous_redirect"},
	{name: "overwrite redirect", command: "cat /tmp/body > /var/log/app.log", rule: "dangerous_redirect"},
	{name: "overwrite redirect attached to source", command: "cat x>/var/log/app.log", rule: "dangerous_redirect"},
	{name: "stderr redirect attached", command: "cat x 2>/etc/passwd", rule: "dangerous_redirect"},
	{name: "redirect quoted target fragment", command: `cat x >/"etc"/passwd`, rule: "dangerous_redirect"},
	{name: "clobber redirect", command: ": >| /etc/passwd", rule: "dangerous_redirect"},
	{name: "attached clobber redirect", command: "cat x>|/etc/passwd", rule: "dangerous_redirect"},
	{name: "stderr clobber redirect", command: "cat x 2>|/etc/passwd", rule: "dangerous_redirect"},
	{name: "arbitrary fd redirect", command: ": 3> /etc/passwd", rule: "dangerous_redirect"},
	{name: "arbitrary fd clobber redirect", command: ": 3>| /etc/passwd", rule: "dangerous_redirect"},
	{name: "chmod recursive", command: "chmod -R 777 /etc", rule: "recursive_permission"},
	{name: "rm long recursive", command: "rm --recursive /tmp/build", rule: "rm_recursive"},
	{name: "chmod long recursive", command: "chmod --recursive 777 /etc", rule: "recursive_permission"},
	{name: "chmod quoted recursive", command: `chmod "-R" 777 /etc`, rule: "recursive_permission"},
	{name: "chown recursive", command: "chown -R root:root /var", rule: "recursive_permission"},
	{name: "chgrp recursive", command: "chgrp -R root /srv", rule: "recursive_permission"},
	{name: "compound", command: "pwd && rm -rf /tmp/build", rule: "rm_recursive"},
	{name: "newline compound", command: "pwd\nrm -rf /tmp/build", rule: "rm_recursive"},
	{name: "background compound", command: "sleep 1 & rm -rf /tmp/build", rule: "rm_recursive"},
}

func TestCheckCommandBlocksDangerousCommands(t *testing.T) {
	for _, test := range dangerousCommandCases {
		t.Run(test.name, func(t *testing.T) {
			got := CheckCommand(test.command)
			if !got.Dangerous {
				t.Fatalf("CheckCommand(%q) did not report danger", test.command)
			}
			if got.Rule != test.rule {
				t.Fatalf("CheckCommand(%q).Rule = %q, want %q", test.command, got.Rule, test.rule)
			}
			if got.Message == "" {
				t.Fatalf("CheckCommand(%q).Message is empty", test.command)
			}
		})
	}
}

func TestCheckCommandAllowsSafeCommands(t *testing.T) {
	tests := []string{
		`echo "rm -rf /"`,
		"rm file.tmp",
		"rm --force file.tmp",
		"rm --dir emptydir",
		// Single named files under user data directories are routine cleanup;
		// only a glob or a recursive delete there is destructive.
		"rm /opt/app/old.log",
		"rm /home/alice/notes.txt",
		"rm /srv/www/index.html",
		"rm /root/backup.tar",
		"rm -f /opt/app/old.log",
		"ls -la /etc",
		"cat /etc/passwd",
		"chmod --reference=/tmp/mode /etc/file",
		"grep root /etc/passwd",
		"tail -n 50 /var/log/syslog",
		"journalctl -p warning",
		"printf '> /etc/passwd\n'",
		"echo ok > /tmp/probe",
		"echo '$(rm -rf /)'",
	}

	for _, command := range tests {
		t.Run(command, func(t *testing.T) {
			got := CheckCommand(command)
			if got.Dangerous {
				t.Fatalf("CheckCommand(%q) = %#v, want safe", command, got)
			}
		})
	}
}

func TestCheckCommandInspectsDoubleQuotedSubstitution(t *testing.T) {
	blocked := []string{
		`echo "$(rm -rf /tmp/x)"`,
		"echo \"`rm -rf /tmp/x`\"",
		`echo "it's $(rm -rf /tmp/x)"`,
		`grep 'a\'; rm -rf /tmp/x; echo ''`,
		`cat <(rm -rf /tmp/x)`,
	}
	for _, command := range blocked {
		if !CheckCommand(command).Dangerous {
			t.Errorf("CheckCommand(%q) passed, want blocked", command)
		}
	}
	allowed := []string{
		`echo '$(rm -rf /tmp/x)'`,
		`echo "\$(rm -rf /tmp/x)"`,
	}
	for _, command := range allowed {
		if CheckCommand(command).Dangerous {
			t.Errorf("CheckCommand(%q) blocked, want allowed", command)
		}
	}
}

func TestShellWrappersUnwrapDashZshEval(t *testing.T) {
	for _, command := range []string{
		`zsh -c "rm -rf /"`,
		`dash -c "rm -rf /"`,
		`ash -c "rm -rf /"`,
		`ksh -c "rm -rf /"`,
		`eval "rm -rf /"`,
		`eval -- "rm -rf /"`,
		`eval rm -rf /`,
	} {
		if got := CheckCommand(command); !got.Dangerous {
			t.Fatalf("CheckCommand(%q) not dangerous", command)
		}
	}
}

func TestCommandSubstitutionCloseParenInsideQuotesDoesNotEndEarly(t *testing.T) {
	// The ) inside the double quotes is literal to the shell; without quote
	// tracking the substitution scanner closes at it and hides the rm payload.
	got := CheckCommand(`echo $(echo ")"; rm -rf /)`)
	if !got.Dangerous {
		t.Fatalf("CheckCommand did not see rm -rf / inside substitution: %#v", got)
	}
	if got.Rule != "rm_recursive" {
		t.Fatalf("unexpected rule: %#v", got)
	}
}

func TestCommandSubstitutionEscapedParenDoesNotEndEarly(t *testing.T) {
	got := CheckCommand(`echo $(echo \); rm -rf /)`)
	if !got.Dangerous {
		t.Fatalf("CheckCommand did not see rm -rf / after escaped paren: %#v", got)
	}
}

func TestCheckSyncDeleteTarget(t *testing.T) {
	for _, dest := range []string{"/", "/etc", "/var", "/usr", "/bin", "/sbin", "/lib", "/boot", "/sys", "/proc", "/dev"} {
		if got := CheckSyncDeleteTarget(dest); !got.Dangerous || got.Rule != "sync_delete_critical_path" {
			t.Fatalf("CheckSyncDeleteTarget(%q)=%#v want dangerous", dest, got)
		}
	}
	for _, dest := range []string{"/opt/app", "/srv/app", "/home/alice/deploy", "/tmp/x"} {
		if got := CheckSyncDeleteTarget(dest); got.Dangerous {
			t.Fatalf("CheckSyncDeleteTarget(%q)=%#v want allowed", dest, got)
		}
	}
}
