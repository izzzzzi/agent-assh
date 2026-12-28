// Package redact provides best-effort secret hygiene for remote command output.
//
// This is NOT a security boundary. Regex matching misses the long tail of secret
// formats, and the raw bytes have already transited the SSH transport before they
// reach this package. Redaction lowers the chance that obvious credentials land in
// an LLM agent's context or in the local output store; treat it as hygiene, not a
// guarantee.
//
// Pagination counts stored lines. A bearer token separated from its scheme
// by a newline is masked together with the intervening whitespace.
package redact

import (
	"regexp"
	"strings"
)

type pattern struct {
	re *regexp.Regexp
	// repl is the replacement template; capture groups keep the non-secret
	// context (key name, separator, URL user) around the masked value.
	repl string
	// Every match must contain a hint after lowercasing. Leave empty to always run the regexp.
	hints []string
}

// Keep the full input together. Whitespace in bearer tokens and assignments can span newlines.
var patterns = []pattern{
	// AWS access key id.
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "[REDACTED:aws_key]", []string{"akia", "asia"}},
	// JWT (three base64url segments).
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`),
		"[REDACTED:jwt]", []string{"eyj"}},
	// Bearer tokens in headers/log lines.
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._\-+/=]{12,}`), "[REDACTED:bearer]", []string{"bearer"}},
	// Password embedded in a URL: scheme://user:password@host.
	{regexp.MustCompile(`(://[^\s:/@]+:)[^\s@/]+(@)`), "${1}[REDACTED:url_password]${2}", []string{"://"}},
	// key=value / key: value assignments for sensitive keys. The key may carry
	// an identifier prefix (DB_PASSWORD, github.token) and a closing quote
	// ("password": ...); it is preserved and only the value is masked.
	{regexp.MustCompile(`(?i)\b((?:[A-Za-z0-9]+[_.-])*(?:` +
		`secret[_-]?(?:access[_-]?)?key(?:[_-]?base)?|` +
		`password|passwd|pwd|secret|token|api[_-]?key|` +
		`access[_-]?key|private[_-]?key|client[_-]?secret)["']?)` +
		`(\s*[:=]\s*)(?:"[^"\n]*"|'[^'\n]*'|[^\s"';,)]+)`), "${1}${2}[REDACTED:secret]",
		// Long s folds to ASCII s in (?i) and stays unchanged in ToLower.
		[]string{"secret", "passw", "pwd", "token", "key", "\u017f"}},
	// Provider tokens recognisable by prefix, wherever they appear.
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,}|` +
		`xox[abprs]-[A-Za-z0-9-]{10,}|sk-[A-Za-z0-9_-]{20,}|AIza[0-9A-Za-z_-]{35})`),
		"[REDACTED:api_token]", []string{"gh", "github_pat_", "xox", "sk-", "aiza"}},
}

var (
	pemBegin = regexp.MustCompile(`-{5}BEGIN [A-Z0-9 ]*PRIVATE KEY-{5}`)
	pemEnd   = regexp.MustCompile(`-{5}END [A-Z0-9 ]*PRIVATE KEY-{5}`)
)

// Result reports how a buffer was redacted.
type Result struct {
	// Count is the number of individual secret matches that were masked.
	Count int
}

// Bytes redacts secrets in data, returning the masked copy and a Result.
func Bytes(data []byte) ([]byte, Result) {
	if len(data) == 0 {
		return data, Result{}
	}
	out, res := String(string(data))
	return []byte(out), res
}

// String redacts secrets in s, returning the masked string and a Result.
func String(s string) (string, Result) {
	if s == "" {
		return s, Result{}
	}
	s, count := redactPEMBlocks(s)

	lower := strings.ToLower(s)
	for _, p := range patterns {
		if !p.possible(lower) {
			continue
		}
		matches := p.re.FindAllStringSubmatchIndex(s, -1)
		if len(matches) == 0 {
			continue
		}
		count += len(matches)
		out := make([]byte, 0, len(s))
		start := 0
		for _, m := range matches {
			out = append(out, s[start:m[0]]...)
			out = p.re.ExpandString(out, p.repl, s, m)
			start = m[1]
		}
		s = string(append(out, s[start:]...))
		lower = strings.ToLower(s)
	}
	return s, Result{Count: count}
}

func (p pattern) possible(lower string) bool {
	for _, hint := range p.hints {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return len(p.hints) == 0
}

// redactPEMBlocks masks every line of a PEM private-key block (the BEGIN/END
// markers and the base64 body) while preserving line count. Counts one redaction
// per block. An unterminated block (BEGIN with no END) is masked through the end
// of the buffer.
func redactPEMBlocks(s string) (string, int) {
	if !pemBegin.MatchString(s) {
		return s, 0
	}
	lines := strings.Split(s, "\n")
	count := 0
	inBlock := false
	for i, line := range lines {
		switch {
		case !inBlock && pemBegin.MatchString(line):
			inBlock = true
			count++
			lines[i] = "[REDACTED:pem]"
		case inBlock && pemEnd.MatchString(line):
			inBlock = false
			lines[i] = "[REDACTED:pem]"
		case inBlock:
			lines[i] = "[REDACTED:pem]"
		}
	}
	return strings.Join(lines, "\n"), count
}
