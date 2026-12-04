package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type sshConfigEntry struct {
	Host         string
	HostName     string
	User         string
	Port         string
	IdentityFile string
	ProxyJump    string
}

func resolveSSHConfig(alias string) (sshConfigEntry, bool) {
	if alias == "" {
		return sshConfigEntry{}, false
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return sshConfigEntry{}, false
	}

	// ssh -G resolves the effective config for an alias, including all
	// inherited options from global config and wildcard hosts. `--` keeps an
	// alias starting with a dash from being parsed as a flag.
	output, err := exec.Command("ssh", "-G", "--", alias).Output()
	if err != nil {
		return sshConfigEntry{}, false
	}

	fileExists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	return parseSSHConfigOutput(alias, home, string(output), fileExists)
}

// parseSSHConfigOutput parses `ssh -G` output for an alias. ssh -G prints one
// identityfile line per configured key, so all values are collected in order
// and the first one that exists on disk wins — ssh itself tries them in order,
// and a missing first key must not shadow a usable second one. When none
// exist, the first configured value is kept as the best available hint.
func parseSSHConfigOutput(alias, home, output string, fileExists func(string) bool) (sshConfigEntry, bool) {
	entry := sshConfigEntry{Host: alias}
	var identityFiles []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.ToLower(parts[0])
		value := strings.TrimSpace(parts[1])

		switch key {
		case "hostname":
			if value != alias {
				entry.HostName = value
			}
		case "user":
			entry.User = value
		case "port":
			if value != "22" {
				entry.Port = value
			}
		case "identityfile":
			// ssh -G returns the full path. Expand ~ if present.
			if strings.HasPrefix(value, "~") {
				value = filepath.Join(home, value[1:])
			}
			identityFiles = append(identityFiles, value)
		case "proxyjump":
			if value != "none" {
				entry.ProxyJump = value
			}
		}
	}

	for _, candidate := range identityFiles {
		if fileExists(candidate) {
			entry.IdentityFile = candidate
			break
		}
	}
	if entry.IdentityFile == "" && len(identityFiles) > 0 {
		entry.IdentityFile = identityFiles[0]
	}

	// If hostname is different, use it; otherwise alias is the hostname.
	if entry.HostName != "" {
		entry.Host = entry.HostName
	}

	if entry.Host == "" && entry.HostName == "" {
		return sshConfigEntry{}, false
	}

	return entry, true
}

func applySSHConfigEntry(opts *sshOptions, entry sshConfigEntry) {
	if entry.HostName != "" {
		opts.Host = entry.HostName
	} else if entry.Host != "" {
		opts.Host = entry.Host
	}
	if entry.User != "" {
		opts.User = entry.User
	}
	if entry.Port != "" {
		if p, err := strconv.Atoi(entry.Port); err == nil && p > 0 && p < 65536 {
			opts.Port = p
		}
	}
	if entry.IdentityFile != "" {
		opts.Identity = entry.IdentityFile
	}
	if entry.ProxyJump != "" {
		opts.Jump = entry.ProxyJump
	}
}
