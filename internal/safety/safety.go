package safety

import "strings"

type Result struct {
	Dangerous bool
	Rule      string
	Message   string
}

type token struct {
	Value  string
	Quoted bool
}

const maxShellDepth = 4

// CheckCommand classifies a command using only the built-in rules.
func CheckCommand(command string) Result {
	return checkCommand(command, nil, 0)
}

// CheckCommandWithPolicy classifies a command using the built-in rules plus an
// additive deny-only policy overlay. A nil policy is equivalent to CheckCommand.
func CheckCommandWithPolicy(command string, policy *Policy) Result {
	return checkCommand(command, policy, 0)
}

func checkCommand(command string, policy *Policy, depth int) Result {
	for _, segment := range splitSegments(command) {
		if depth < maxShellDepth {
			for _, script := range commandSubstitutionScripts(segment) {
				if result := checkCommand(script, policy, depth+1); result.Dangerous {
					return result
				}
			}
		}
		tokens := shellFields(segment)
		if result := checkSegment(tokens, policy, depth); result.Dangerous {
			return result
		}
	}
	return Result{}
}

func checkSegment(tokens []token, policy *Policy, depth int) Result {
	tokens = groupCommandTokens(tokens)
	tokens = commandTokens(tokens)
	if len(tokens) == 0 {
		return Result{}
	}
	name := commandName(tokens[0].Value)
	args := tokens[1:]

	if result := policy.check(name); result.Dangerous {
		return result
	}

	switch {
	case name == "env":
		if depth < maxShellDepth {
			if script, ok := envSplitString(args); ok {
				return checkCommand(script, policy, depth+1)
			}
		}
		tokens = envCommandTokens(args)
		if len(tokens) == 0 {
			return Result{}
		}
		return checkSegment(tokens, policy, depth)
	case name == "bash" || name == "sh" || name == "dash" || name == "zsh" || name == "ash" || name == "ksh":
		if depth < maxShellDepth {
			if script, ok := shellCommandScript(args); ok {
				return checkCommand(script, policy, depth+1)
			}
		}
	case name == "eval":
		if depth < maxShellDepth && len(args) > 0 {
			return checkEvalScript(args, policy, depth)
		}
	case name == "rm":
		if hasRecursiveFlag(args) {
			return danger("rm_recursive")
		}
		if hasCriticalPath(args) {
			return danger("rm_critical_path")
		}
		// A glob under a user data directory can wipe a whole account or app
		// tree; a single named file there is routine and stays allowed.
		if hasUserDataPathGlob(args) {
			return danger("rm_critical_path")
		}
	case name == "find":
		if hasLiteralArg(args, "-delete") {
			return danger("find_delete")
		}
	case name == "mkfs" || strings.HasPrefix(name, "mkfs.") || name == "wipefs" || name == "shred":
		return danger("filesystem_wipe")
	case name == "dd":
		if hasDangerousDDOutput(args) {
			return danger("dd_dangerous_output")
		}
	case name == "chmod" || name == "chown" || name == "chgrp":
		if hasRecursiveFlag(args) && (hasCriticalPath(args) || hasUserDataPath(args)) {
			return danger("recursive_permission")
		}
	}

	if hasDangerousRedirect(tokens) {
		return danger("dangerous_redirect")
	}
	return Result{}
}

// checkEvalScript classifies the command line built by eval. A leading -- is
// getopt noise and does not become part of the script.
func checkEvalScript(args []token, policy *Policy, depth int) Result {
	if depth >= maxShellDepth || len(args) == 0 {
		return Result{}
	}
	parts := make([]string, 0, len(args))
	for i, arg := range args {
		if i == 0 && arg.Value == "--" && !arg.Quoted {
			continue
		}
		parts = append(parts, arg.Value)
	}
	if len(parts) == 0 {
		return Result{}
	}
	return checkCommand(strings.Join(parts, " "), policy, depth+1)
}

func danger(rule string) Result {
	return Result{
		Dangerous: true,
		Rule:      rule,
		Message:   "matched destructive pattern: " + rule,
	}
}

func commandName(value string) string {
	value = strings.TrimLeft(value, "{(")
	value = strings.TrimRight(value, "})")
	value = strings.TrimRight(value, "/")
	if index := strings.LastIndex(value, "/"); index >= 0 {
		return value[index+1:]
	}
	return value
}

func groupCommandTokens(tokens []token) []token {
	if len(tokens) == 0 || tokens[0].Quoted {
		return tokens
	}
	switch tokens[0].Value {
	case "{", "(":
		tokens = tokens[1:]
	default:
		value := tokens[0].Value
		if strings.HasPrefix(value, "(") && value != "(" {
			tokens = append([]token{{Value: strings.TrimPrefix(value, "("), Quoted: tokens[0].Quoted}}, tokens[1:]...)
		}
	}
	if len(tokens) == 0 {
		return tokens
	}
	last := len(tokens) - 1
	if !tokens[last].Quoted && (tokens[last].Value == "}" || tokens[last].Value == ")") {
		return tokens[:last]
	}
	if !tokens[last].Quoted && strings.HasSuffix(tokens[last].Value, ")") && tokens[last].Value != ")" {
		tokens[last].Value = strings.TrimSuffix(tokens[last].Value, ")")
	}
	return tokens
}

func commandTokens(tokens []token) []token {
	for len(tokens) > 0 {
		value := tokens[0].Value
		switch value {
		case "sudo":
			tokens = tokens[1:]
			for len(tokens) > 0 {
				value = tokens[0].Value
				if value == "--" {
					tokens = tokens[1:]
					break
				}
				if !strings.HasPrefix(value, "-") {
					break
				}
				if sudoOptionTakesOperand(value) {
					tokens = tokens[1:]
					if len(tokens) > 0 {
						tokens = tokens[1:]
					}
					continue
				}
				tokens = tokens[1:]
			}
		case "command", "builtin", "exec", "nohup", "nice", "time", "ionice":
			tokens = tokens[1:]
		case "env":
			if _, ok := envSplitString(tokens[1:]); ok {
				return tokens
			}
			return envCommandTokens(tokens[1:])
		default:
			if isEnvAssignment(tokens[0]) {
				tokens = tokens[1:]
				continue
			}
			return tokens
		}
	}
	return tokens
}

func envCommandTokens(tokens []token) []token {
	for len(tokens) > 0 {
		value := tokens[0].Value
		if isEnvAssignment(tokens[0]) {
			tokens = tokens[1:]
			continue
		}
		if value == "--" {
			return tokens[1:]
		}
		if !strings.HasPrefix(value, "-") {
			return tokens
		}
		if envOptionTakesOperand(value) {
			tokens = tokens[1:]
			if len(tokens) > 0 {
				tokens = tokens[1:]
			}
			continue
		}
		tokens = tokens[1:]
	}
	return tokens
}

func sudoOptionTakesOperand(value string) bool {
	switch value {
	case "-u", "--user", "-g", "--group", "-h", "--host", "-p", "--prompt",
		"-D", "--chdir", "-T", "--command-timeout", "-C", "--close-from", "-R", "--chroot":
		return true
	default:
		return false
	}
}

func envOptionTakesOperand(value string) bool {
	switch value {
	case "-u", "--unset", "-C", "--chdir":
		return true
	default:
		return false
	}
}

func isEnvAssignment(tok token) bool {
	index := strings.IndexByte(tok.Value, '=')
	if index <= 0 {
		return false
	}
	for i, r := range tok.Value[:index] {
		if i == 0 {
			if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && r != '_' {
				return false
			}
			continue
		}
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func shellCommandScript(tokens []token) (string, bool) {
	for i := 0; i < len(tokens); i++ {
		value := tokens[i].Value
		if value == "--" {
			continue
		}
		if shellOptionTakesOperand(value) {
			i++
			continue
		}
		if shellOptionRunsCommand(value) {
			if i+1 < len(tokens) {
				return tokens[i+1].Value, true
			}
			return "", false
		}
		if strings.HasPrefix(value, "-") {
			continue
		}
		return "", false
	}
	return "", false
}

func shellOptionTakesOperand(value string) bool {
	switch value {
	case "-o", "-O", "--option", "--shopt", "--rcfile", "--init-file":
		return true
	default:
		return false
	}
}

func shellOptionRunsCommand(value string) bool {
	if value == "-c" {
		return true
	}
	return strings.HasPrefix(value, "-") && !strings.HasPrefix(value, "--") && strings.Contains(value[1:], "c")
}

func envSplitString(tokens []token) (string, bool) {
	for len(tokens) > 0 {
		value := tokens[0].Value
		if isEnvAssignment(tokens[0]) {
			tokens = tokens[1:]
			continue
		}
		if value == "--" {
			return "", false
		}
		if value == "-S" || value == "--split-string" {
			if len(tokens) > 1 {
				return tokens[1].Value, true
			}
			return "", false
		}
		if strings.HasPrefix(value, "--split-string=") {
			return strings.TrimPrefix(value, "--split-string="), true
		}
		if !strings.HasPrefix(value, "-") {
			return "", false
		}
		if envOptionTakesOperand(value) {
			tokens = tokens[1:]
			if len(tokens) > 0 {
				tokens = tokens[1:]
			}
			continue
		}
		tokens = tokens[1:]
	}
	return "", false
}

// CheckSyncDeleteTarget classifies the destination of `transfer sync --delete`.
// A recursive delete mirrored into a system directory can brick the host, so
// critical paths are refused outright. User data and application directories
// (/opt, /srv, /home, /tmp) stay allowed: mirror-deploying into them is the
// normal use case for --delete.
func CheckSyncDeleteTarget(dest string) Result {
	if criticalPath(dest) {
		return danger("sync_delete_critical_path")
	}
	return Result{}
}

// CheckRmRecursiveTarget classifies the target of a recursive delete for a
// caller that has no confirmation flow. rm_recursive fires on every recursive
// rm because an interactive operator can confirm; here recursion into a system
// or user data tree is refused outright, while recursion into scratch locations
// such as /tmp is the routine use case the operation exists for.
func CheckRmRecursiveTarget(path string) Result {
	if criticalPath(path) || userDataPath(path) {
		return danger("rm_recursive")
	}
	return Result{}
}
