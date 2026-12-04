package safety

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

//go:embed profiles_default.json
var defaultProfilesData []byte

// Profile defines an allow-list of command patterns.
type Profile struct {
	Allow []string `json:"allow"`
}

// Profiles is a map of named profiles loaded from JSON.
type Profiles struct {
	Profile map[string]Profile `json:"profile"`
}

// DefaultProfilePath returns ~/.config/assh/profiles.json (respecting XDG_CONFIG_HOME).
func DefaultProfilePath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "assh", "profiles.json")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "assh", "profiles.json")
}

// ensureDefaultProfiles writes bundled defaults if the file doesn't exist.
func ensureDefaultProfiles(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, defaultProfilesData, 0o600)
}

// LoadProfiles reads and parses a profiles JSON file. On first run, seeds
// bundled defaults. Returns (nil, nil) if the file does not exist and
// defaults were seeded. Like the safety policy, a present file that is not a
// regular file, is group/other-accessible, or is owned by someone else is
// rejected: profiles restrict what a session may run, so a tampered file must
// fail closed rather than silently widen the allow-list.
func LoadProfiles(path string) (*Profiles, error) {
	if err := ensureDefaultProfiles(path); err != nil {
		return nil, fmt.Errorf("seeding default profiles: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("profiles: %s is not a regular file", path)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("profiles: %s has insecure permissions %#o (group/other access)", path, perm)
	}
	if err := checkOwnership(path, info); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var p Profiles
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("profiles: %w", err)
	}
	return &p, nil
}

// matchPattern checks if tokenized command matches a profile allow pattern.
//
// Wildcards:
//   - "*" as a whole token matches any remaining tokens
//   - "*" within a path component matches any chars (e.g. "/var/log/*" matches "/var/log/syslog")
//
// Examples:
//
//	pattern "journalctl *"         matches ["journalctl", "-u", "nginx"]
//	pattern "df -h"                matches ["df", "-h"]
//	pattern "cat /var/log/*"       matches ["cat", "/var/log/syslog"]
//	pattern "*"                    matches everything
func matchPattern(pattern string, args []string) bool {
	parts := strings.Fields(pattern)
	if len(parts) == 0 || len(args) == 0 {
		return false
	}
	// command name must match exactly
	if !wildcardMatch(parts[0], args[0]) {
		return false
	}
	pi, ai := 1, 1
	for pi < len(parts) && ai < len(args) {
		if parts[pi] == "*" {
			return true
		}
		if !wildcardMatch(parts[pi], args[ai]) {
			return false
		}
		pi++
		ai++
	}
	// pattern has more parts — must be trailing wildcard
	if pi < len(parts) {
		return parts[pi] == "*"
	}
	// all pattern parts matched and no extra args
	return ai >= len(args)
}

// wildcardMatch checks if s matches pattern, where * matches any chars.
// Any number of wildcards is supported; each * backtracks one position at a
// time so `ab*bc` does not match `abc` (the prefix and suffix would have to
// overlap) while `a*b*c` matches `axbyc`.
func wildcardMatch(pattern, s string) bool {
	pi, si := 0, 0
	starP, starS := -1, 0
	for pi < len(pattern) || si < len(s) {
		if pi < len(pattern) && si < len(s) && pattern[pi] == s[si] {
			pi++
			si++
			continue
		}
		if pi < len(pattern) && pattern[pi] == '*' {
			starP = pi
			starS = si
			pi++
			continue
		}
		if starP >= 0 && starS < len(s) {
			starS++
			pi = starP + 1
			si = starS
			continue
		}
		return false
	}
	return true
}

// fdDupRedirect matches descriptor duplications such as 2>&1. They write to no
// file, and left in place their '&' would be read as a command separator.
var fdDupRedirect = regexp.MustCompile(`\d*>&\d+`)

// Match checks whether command is allowed by the named profile.
// Returns non-dangerous Result if allowed, dangerous Result if denied or profile not found.
//
// Every segment of a compound command (split on ; | && & and newlines) must
// match an allow pattern on its own, so `cat x; rm y` is not let through on the
// strength of its first word. Command substitution and redirects into files are
// denied outright: an allow-listed command must not carry a second one inside.
func (p *Profiles) Match(profileName string, command string) Result {
	command = strings.TrimSpace(command)
	if command == "" {
		return Result{Dangerous: true, Rule: "profile", Message: "empty command"}
	}
	profile, ok := p.Profile[profileName]
	if !ok {
		return Result{
			Dangerous: true,
			Rule:      "profile:not_found",
			Message:   fmt.Sprintf("profile '%s' not found", profileName),
		}
	}
	for _, pattern := range profile.Allow {
		if pattern == "*" {
			return Result{Dangerous: false}
		}
	}
	deny := func(what string) Result {
		return Result{
			Dangerous: true,
			Rule:      "profile:" + profileName,
			Message:   fmt.Sprintf("'%s' is not in profile '%s'", what, profileName),
		}
	}
	matched := false
	for _, segment := range splitSegments(fdDupRedirect.ReplaceAllString(command, "")) {
		if len(commandSubstitutionScripts(segment)) > 0 {
			return deny(strings.TrimSpace(segment) + " (command substitution)")
		}
		words, ok := profileWords(shellFields(segment))
		if !ok {
			return deny(strings.TrimSpace(segment) + " (redirect into a file)")
		}
		if len(words) == 0 {
			continue
		}
		if !profile.allows(words) {
			return deny(strings.TrimSpace(segment))
		}
		matched = true
	}
	if !matched {
		return Result{Dangerous: true, Rule: "profile", Message: "empty command"}
	}
	return Result{Dangerous: false}
}

func (p Profile) allows(words []string) bool {
	for _, pattern := range p.Allow {
		if matchPattern(pattern, words) {
			return true
		}
	}
	return false
}

// profileWords reduces a tokenized segment to the words an allow pattern is
// matched against. Grouping braces and redirects to /dev/null are dropped; any
// other output redirect makes the segment unmatchable (ok is false).
func profileWords(tokens []token) (words []string, ok bool) {
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if t.Quoted {
			words = append(words, t.Value)
			continue
		}
		switch {
		case t.Value == "{" || t.Value == "}" || t.Value == "(" || t.Value == ")":
			continue
		case t.Value == ">" || t.Value == ">|" || isFDRedirect(t.Value):
			if i+1 >= len(tokens) || tokens[i+1].Value != "/dev/null" {
				return nil, false
			}
			i++
			continue
		}
		words = append(words, t.Value)
	}
	return words, true
}

func isFDRedirect(value string) bool {
	return len(value) > 1 && strings.HasSuffix(value, ">") && isDigits(value[:len(value)-1])
}
