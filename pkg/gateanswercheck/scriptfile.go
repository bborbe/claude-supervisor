// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

var (
	scriptExtRe            = regexp.MustCompile(`\.(sh|bash|zsh|py|js|mjs|cjs|ts|rb|pl|php)$`)
	python3Re              = regexp.MustCompile(`^python(?:2|3)?(?:\.\d+)?$`)
	shortFlagRe            = regexp.MustCompile(`^-[A-Za-z]+$`)
	assignmentRe           = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=.*`)
	envKeyRe               = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	versionedInterpreterRe = regexp.MustCompile(`^([a-z][a-z0-9_-]*?)[-_]?\d+(?:\.\d+)*$`)
)

var wrapperWords = map[string]bool{
	"env": true, "time": true, "nohup": true, "exec": true, "nice": true,
	"command": true, "builtin": true, "stdbuf": true, "setsid": true, "timeout": true,
	"noglob": true, "nocorrect": true,
}
var extendedWrappers = map[string]bool{
	"caffeinate": true, "flock": true, "taskset": true, "ionice": true, "chrt": true,
	"chroot": true, "unshare": true, "bwrap": true, "firejail": true, "watch": true,
	"parallel": true, "unbuffer": true, "script": true, "nsenter": true, "strace": true, "ltrace": true,
	"arch": true, "xcrun": true, "sandbox-exec": true, "sudo": true, "doas": true, "su": true,
	"xvfb-run": true, "systemd-run": true, "dbus-run-session": true, "runuser": true,
	"sg": true, "pkexec": true, "setpriv": true, "rlwrap": true, "chpst": true,
}
var runnerWords = map[string]bool{"uv": true, "uvx": true, "npx": true, "pnpx": true, "bunx": true, "pipx": true, "poetry": true, "pdm": true, "hatch": true, "rye": true}
var interpreterWords = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "ash": true,
	"mksh": true, "pdksh": true, "yash": true, "posh": true, "oksh": true,
	"python": true, "python3": true, "node": true, "deno": true, "bun": true,
	"perl": true, "ruby": true, "php": true, "tsx": true, "ts-node": true, "osascript": true, "csh": true, "tcsh": true,
	"nodejs": true, "pypy": true, "pypy3": true, "rscript": true, "pwsh": true, "tclsh": true,
	"awk": true, "gawk": true, "mawk": true, "nawk": true, "lua": true, "luajit": true, "busybox": true,
	"expect": true, "wish": true, "julia": true, "groovy": true, "scala": true, "elixir": true,
	"escript": true, "swift": true, "java": true, "raku": true, "rakudo": true, "hhvm": true,
	"php-cgi": true, "r": true, "toybox": true,
}
var shellWords = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "csh": true, "tcsh": true, "ash": true, "mksh": true, "pdksh": true, "yash": true, "posh": true, "oksh": true}
var longInlineOptions = map[string]bool{"--eval": true, "--print": true, "--command": true}

const (
	quotedLT = "\x01"
	quotedGT = "\x02"
)

// RunsScriptFile reports whether any segment runs code no check here has read.
// It fails closed on lex errors, deep nesting, unreadable forms and path-qualified tools.
func RunsScriptFile(cmd string, entries []permissiontier.AllowlistEntry) bool {
	return runsScriptFileDepth(cmd, entries, 0)
}

//nolint:gocognit // one segment loop over lexer output; splitting would scatter the fail-closed checks
func runsScriptFileDepth(cmd string, entries []permissiontier.AllowlistEntry, depth int) bool {
	if depth > 8 {
		return true
	}
	if strings.Contains(cmd, "\\\n") || strings.Contains(cmd, "\\\r\n") {
		return true
	}
	lex, err := permissiontier.Lex(cmd)
	if err != nil {
		return true
	}
	for _, inner := range lex.Nested {
		if runsScriptFileDepth(inner, entries, depth+1) {
			return true
		}
	}
	for _, heredoc := range lex.Heredocs {
		if heredoc.Quoted {
			continue
		}
		body := strings.ReplaceAll(strings.ReplaceAll(heredoc.Body, "\\\r\n", ""), "\\\n", "")
		if strings.Contains(body, "$(") || strings.Contains(body, "`") {
			return true
		}
	}
	pendingRedirect := false
	for _, segment := range lex.Segments {
		if pendingRedirect {
			segment = dropFirstShellWord(segment)
			pendingRedirect = false
			if strings.TrimSpace(segment) == "" {
				continue
			}
		}
		if segmentNeedsNextTarget(segment) {
			pendingRedirect = true
		}
		if strings.Contains(segment, ">|") &&
			runsScriptFileDepth(strings.ReplaceAll(segment, ">|", "> |"), entries, depth+1) {
			// The lexer keeps bash's clobber `>|` as one redirect token (the prod redirect
			// check needs its target). Re-read the segment split at the `|`, so a command
			// after the redirect target is still checked the way a pipe's right side is.
			return true
		}
		argv, force := rawSegmentArgv(segment)
		if force {
			return true
		}
		if len(argv) > 0 && strings.ContainsAny(argv[0], " \t\n") {
			return true
		}
		if argvRunsScript(argv, entries, depth) {
			return true
		}
	}
	return false
}

func isPathQualifiedNonSystem(word string) bool {
	if !strings.Contains(word, "/") {
		return false
	}
	if strings.HasPrefix(word, "/") && systemBinaryDir(filepath.Dir(word)) {
		return false
	}
	return true
}

func dangerousEnvAssignment(token string) bool {
	idx := strings.Index(token, "=")
	if idx <= 0 {
		return false
	}
	key := strings.TrimSuffix(token[:idx], "+")
	if key == "" {
		return false
	}
	if !envKeyRe.MatchString(key) {
		return true
	}
	switch strings.ToUpper(key) {
	case "BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS", "PS0", "PS1", "PS2", "PS3", "PS4",
		"PROMPT_COMMAND", "BASH_LOADABLES_PATH", "GLOBIGNORE",
		"LD_PRELOAD", "LD_LIBRARY_PATH", "LD_AUDIT", "DYLD_INSERT_LIBRARIES", "DYLD_LIBRARY_PATH",
		"DYLD_FRAMEWORK_PATH", "PATH", "NODE_OPTIONS", "NODE_PATH", "NODE_REPL_EXTERNAL_MODULE",
		"PERL5OPT", "PERL5LIB", "PERLLIB", "PERL5DB", "RUBYOPT", "RUBYLIB",
		"PYTHONPATH", "PYTHONSTARTUP", "PYTHONHOME", "PYTHONBREAKPOINT", "PYTHONINSPECT",
		"EDITOR", "VISUAL", "GOFLAGS", "MAKEFLAGS", "MFLAGS", "GNUMAKEFLAGS",
		"LESSOPEN", "LESSCLOSE", "PAGER", "MANPAGER", "SYSTEMD_PAGER", "GH_PAGER", "BROWSER",
		"ZDOTDIR", "XDG_CONFIG_HOME", "SSH_ASKPASS", "SUDO_ASKPASS", "SUDO_EDITOR", "KUBE_EDITOR",
		"HOME", "EXINIT", "VIMINIT", "GVIMINIT", "TAR_OPTIONS", "RSYNC_RSH",
		"JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS", "GCONV_PATH", "FPATH",
		"AWKLIBPATH", "AWKPATH", "OPENSSL_CONF", "LUA_INIT", "LUA_PATH", "LUA_CPATH",
		"R_PROFILE", "R_PROFILE_USER", "R_ENVIRON", "R_ENVIRON_USER":
		return true
	}
	upper := strings.ToUpper(key)
	for _, prefix := range []string{"GIT_", "BASH_FUNC_", "LD_", "DYLD_", "LUA_INIT_"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func stripKeywords(tokens []string) ([]string, bool) {
	for len(tokens) > 0 {
		switch tokens[0] {
		case "!", "{", "}", "then", "do", "else", "elif", "if", "while", "until":
			tokens = tokens[1:]
			continue
		case "function", "coproc":
			return nil, true
		}
		break
	}
	return tokens, false
}

// rawSegmentArgv tokenises one segment quote-aware, strips redirects and keywords, and unwraps
// command wrappers while consuming their option operands. `force` reports a wrapper form that
// must fail closed (`env -S`).
//
//nolint:funlen,gocognit,nestif,maintidx,gocyclo // one linear shell-token pass; splitting would scatter the redirect and option tables
func rawSegmentArgv(segment string) ([]string, bool) {
	tokens := splitShellWords(segment)
	normalised := make([]string, 0, len(tokens))
	for idx := 0; idx < len(tokens); idx++ {
		token := tokens[idx]
		if isRedirectToken(token) {
			if redirectConsumesNext(token) && idx+1 < len(tokens) {
				idx++
			}
			continue
		}
		if cut := strings.IndexAny(token, "<>"); cut > 0 {
			prefix := strings.TrimSuffix(token[:cut], "&")
			if prefix != "" {
				normalised = append(normalised, prefix)
			}
			continue
		}
		normalised = append(normalised, token)
	}
	tokens = normalised
	var forced bool
	for {
		tokens, forced = stripKeywords(tokens)
		if forced {
			return nil, true
		}
		for len(tokens) > 0 && assignmentRe.MatchString(tokens[0]) {
			if dangerousEnvAssignment(tokens[0]) {
				return nil, true
			}
			tokens = tokens[1:]
		}
		if len(tokens) > 0 && envExportsDangerous(tokens) {
			return nil, true
		}
		if len(tokens) == 0 {
			break
		}
		if isPathQualifiedNonSystem(tokens[0]) {
			return nil, true
		}
		head := strings.ToLower(filepath.Base(tokens[0]))
		if extendedWrappers[head] {
			return nil, true
		}
		if !wrapperWords[head] {
			break
		}
		tokens = tokens[1:]
		for len(tokens) > 0 && assignmentRe.MatchString(tokens[0]) {
			if dangerousEnvAssignment(tokens[0]) {
				return nil, true
			}
			tokens = tokens[1:]
		}
		durationSeen := false
		for len(tokens) > 0 {
			token := tokens[0]
			if token == "--" {
				tokens = tokens[1:]
				if head == "timeout" {
					continue
				}
				break
			}
			if head == "env" && envSplitStringOption(token) {
				return nil, true
			}
			if takesNext, recognized := wrapperOptionOperand(head, token); recognized {
				tokens = tokens[1:]
				if takesNext {
					if len(tokens) == 0 {
						return nil, true
					}
					tokens = tokens[1:]
				}
				continue
			}
			if token == "-" && head == "env" {
				tokens = tokens[1:]
				continue
			}
			if strings.HasPrefix(token, "-") && token != "-" {
				tokens = tokens[1:]
				continue
			}
			if head == "timeout" && !durationSeen {
				durationSeen = true
				tokens = tokens[1:]
				continue
			}
			if head == "env" && isEnvAssignment(token) {
				if dangerousEnvAssignment(token) {
					return nil, true
				}
				tokens = tokens[1:]
				continue
			}
			break
		}
	}
	return restoreQuotedRedirects(tokens), false
}

func segmentNeedsNextTarget(segment string) bool {
	tokens := splitShellWords(segment)
	if len(tokens) == 0 {
		return false
	}
	last := tokens[len(tokens)-1]
	return isRedirectToken(last) && redirectConsumesNext(last)
}

//nolint:gocognit // one quote-aware rune scan
func dropFirstShellWord(segment string) string {
	runes := []rune(segment)
	var quote rune
	i := 0
	for ; i < len(runes); i++ {
		r := runes[i]
		switch quote {
		case 0:
			if r == ' ' || r == '\t' || r == '\n' {
				return string(runes[i:])
			}
			if r == '\'' || r == '"' {
				quote = r
			} else if r == '\\' && i+1 < len(runes) {
				i++
			}
		case '\'':
			if r == '\'' {
				quote = 0
			}
		case '"':
			if r == '"' {
				quote = 0
			} else if r == '\\' && i+1 < len(runes) {
				i++
			}
		}
	}
	return ""
}

func restoreQuotedRedirects(tokens []string) []string {
	out := make([]string, len(tokens))
	for i, token := range tokens {
		token = strings.ReplaceAll(token, quotedLT, "<")
		token = strings.ReplaceAll(token, quotedGT, ">")
		out[i] = token
	}
	return out
}

func normalizeInterpreterBase(base string) string {
	if python3Re.MatchString(base) {
		return "python3"
	}
	if interpreterWords[base] || shellWords[base] || runnerWords[base] {
		return base
	}
	if match := versionedInterpreterRe.FindStringSubmatch(base); match != nil {
		candidate := match[1]
		if interpreterWords[candidate] || shellWords[candidate] || runnerWords[candidate] {
			return candidate
		}
	}
	return base
}

func tokensMentionScript(tokens []string) bool {
	for _, token := range tokens {
		base := normalizeInterpreterBase(strings.ToLower(filepath.Base(token)))
		if interpreterWords[base] || runnerWords[base] || base == "xargs" || base == "find" {
			return true
		}
		if strings.HasPrefix(token, "./") || strings.HasPrefix(token, "../") || strings.HasPrefix(token, "~/") ||
			strings.HasPrefix(token, "/") || scriptExtRe.MatchString(token) {
			return true
		}
	}
	return false
}

func redirectConsumesNext(token string) bool {
	last := strings.LastIndexAny(token, "<>")
	if last < 0 {
		return false
	}
	if last == len(token)-1 {
		return true
	}
	return last == len(token)-2 && (token[len(token)-1] == '&' || token[len(token)-1] == '|')
}

func isRedirectToken(token string) bool {
	if strings.HasPrefix(token, ">") || strings.HasPrefix(token, "<") || strings.HasPrefix(token, "&>") {
		return true
	}
	if strings.HasPrefix(token, "{") {
		if end := strings.Index(token, "}"); end > 0 && end+1 < len(token) {
			rest := token[end+1:]
			if strings.HasPrefix(rest, ">") || strings.HasPrefix(rest, "<") {
				return true
			}
		}
	}
	idx := 0
	for idx < len(token) && token[idx] >= '0' && token[idx] <= '9' {
		idx++
	}
	return idx > 0 && idx < len(token) && (token[idx] == '>' || token[idx] == '<')
}

func isEnvAssignment(token string) bool {
	if strings.HasPrefix(token, "-") {
		return false
	}
	idx := strings.Index(token, "=")
	return idx > 0
}

func envExportsDangerous(tokens []string) bool {
	switch tokens[0] {
	case "export", "declare", "readonly", "local", "typeset":
		for _, token := range tokens[1:] {
			if strings.ContainsAny(token, "$`") || strings.Contains(token, "__SUBST__") ||
				strings.Contains(token, "__HERESTRING__") || hasBraceExpansion(token) || hasGlobExpansion(token) {
				return true
			}
			if dangerousEnvAssignment(token) {
				return true
			}
		}
	}
	return false
}

func envSplitStringOption(token string) bool {
	if token == "-S" || strings.HasPrefix(token, "-S") {
		return true
	}
	name := token
	if idx := strings.Index(name, "="); idx >= 0 {
		name = name[:idx]
	}
	if strings.HasPrefix(name, "--split-string") {
		return true
	}
	if strings.HasPrefix(name, "--") && len(name) > 2 && strings.HasPrefix("--split-string", name) {
		return true
	}
	if !strings.HasPrefix(token, "-") || strings.HasPrefix(token, "--") {
		return false
	}
	body := token[1:]
	for idx := 0; idx < len(body); idx++ {
		ch := body[idx]
		if ch == 'S' {
			return true
		}
		if strings.ContainsRune("uC", rune(ch)) {
			return false
		}
	}
	return false
}

func wrapperOptionOperand(head, token string) (bool, bool) {
	if !strings.HasPrefix(token, "-") || token == "-" {
		return false, false
	}
	if idx := strings.Index(token, "="); idx >= 0 {
		return false, wrapperOperandOption(head, token[:idx])
	}
	if len(token) == 2 || strings.HasPrefix(token, "--") {
		if wrapperOperandOption(head, token) {
			return true, true
		}
		return false, false
	}
	letters := wrapperShortOperandLetters(head)
	body := token[1:]
	for idx := 0; idx < len(body); idx++ {
		if !strings.ContainsRune(letters, rune(body[idx])) {
			continue
		}
		if idx == len(body)-1 {
			return true, true
		}
		return false, true
	}
	return false, false
}

func wrapperShortOperandLetters(head string) string {
	switch head {
	case "env":
		return "uCSaP"
	case "nice":
		return "n"
	case "timeout":
		return "sk"
	case "time":
		return "of"
	case "stdbuf":
		return "ioe"
	case "exec":
		return "a"
	}
	return ""
}

//nolint:gocognit // one per-wrapper option table
func wrapperOperandOption(head, option string) bool {
	var longs []string
	switch head {
	case "env":
		longs = []string{"--unset", "--chdir", "--split-string", "--argv0"}
		if option == "-u" || option == "-C" || option == "-S" || option == "-a" || option == "-P" {
			return true
		}
	case "nice":
		longs = []string{"--adjustment"}
		if option == "-n" {
			return true
		}
	case "timeout":
		longs = []string{"--signal", "--kill-after"}
		if option == "-s" || option == "-k" {
			return true
		}
	case "time":
		longs = []string{"--output", "--format"}
		if option == "-o" || option == "-f" {
			return true
		}
	case "stdbuf":
		longs = []string{"--input", "--output", "--error"}
		if option == "-i" || option == "-o" || option == "-e" {
			return true
		}
	case "exec":
		return option == "-a"
	}
	if strings.HasPrefix(option, "--") && len(option) > 2 {
		for _, full := range longs {
			if strings.HasPrefix(full, option) {
				return true
			}
		}
	}
	return false
}

func dangerousGitConfigKey(lowerKey string) bool {
	return strings.HasPrefix(lowerKey, "alias.") || strings.HasPrefix(lowerKey, "filter.") ||
		strings.HasPrefix(lowerKey, "pager.") ||
		lowerKey == "core.pager" || lowerKey == "core.fsmonitor" || lowerKey == "core.editor" ||
		lowerKey == "core.hookspath" || lowerKey == "core.sshcommand" || lowerKey == "core.gitproxy" ||
		lowerKey == "sequence.editor" || lowerKey == "gpg.program" || lowerKey == "gpg.ssh.program" ||
		lowerKey == "core.askpass" || lowerKey == "core.alternaterefscommand" ||
		lowerKey == "diff.external" || strings.Contains(lowerKey, ".textconv") ||
		strings.Contains(lowerKey, ".command") || strings.Contains(lowerKey, ".cmd") ||
		strings.HasSuffix(lowerKey, ".driver") || strings.HasSuffix(lowerKey, ".uploadpack") ||
		strings.HasSuffix(lowerKey, ".receivepack") ||
		strings.HasSuffix(lowerKey, ".helper")
}

func gitConfigValueExecutable(value string) bool {
	return strings.ContainsAny(value, "!$`") || tokensMentionScript(splitShellWords(value))
}

//nolint:funlen,gocognit,gocyclo,nestif // one git global option parser
func parseGitGlobal(args []string) (string, []string, []string, bool) {
	var configs []string
	longValue := []string{"--git-dir", "--work-tree", "--namespace", "--super-prefix", "--attr-source", "--config-env"}
	longBool := []string{"--bare", "--no-pager", "--paginate", "--no-replace-objects", "--literal-pathspecs",
		"--glob-pathspecs", "--noglob-pathspecs", "--icase-pathspecs", "--no-optional-locks", "--version",
		"--help", "--html-path", "--man-path", "--info-path", "--no-advice"}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-" {
			return "", nil, nil, true
		}
		if !strings.HasPrefix(arg, "-") {
			return arg, args[i+1:], configs, false
		}
		if arg == "--" {
			return "", nil, nil, true
		}
		if strings.HasPrefix(arg, "--") {
			name := arg
			hasEq := false
			if idx := strings.Index(name, "="); idx >= 0 {
				name = name[:idx]
				hasEq = true
			}
			if name == "--exec-path" || (len(name) >= 3 && strings.HasPrefix("--exec-path", name)) {
				return "", nil, nil, true
			}
			if name == "--config-env" || (len(name) >= 3 && strings.HasPrefix("--config-env", name)) {
				return "", nil, nil, true
			}
			matchedValue := false
			for _, full := range longValue {
				if full == name || (len(name) >= 3 && strings.HasPrefix(full, name)) {
					matchedValue = true
					break
				}
			}
			if matchedValue {
				if !hasEq {
					if i+1 >= len(args) {
						return "", nil, nil, true
					}
					i++
				}
				continue
			}
			matchedBool := false
			for _, full := range longBool {
				if full == name || (len(name) >= 3 && strings.HasPrefix(full, name)) {
					matchedBool = true
					break
				}
			}
			if matchedBool {
				continue
			}
			return "", nil, nil, true
		}
		switch {
		case arg == "-C" || arg == "-c":
			if i+1 >= len(args) {
				return "", nil, nil, true
			}
			if arg == "-c" {
				configs = append(configs, args[i+1])
			}
			i++
		case strings.HasPrefix(arg, "-C") && len(arg) > 2:
			continue
		case strings.HasPrefix(arg, "-c") && len(arg) > 2:
			configs = append(configs, arg[2:])
		case arg == "-p" || arg == "-P" || arg == "-h" || arg == "-v":
			continue
		default:
			return "", nil, nil, true
		}
	}
	return "", nil, configs, false
}

func gitConfigExecutable(value string) bool {
	key, setting, _ := strings.Cut(value, "=")
	return dangerousGitConfigKey(strings.ToLower(key)) || gitConfigValueExecutable(setting)
}

//nolint:funlen,gocognit,nestif,maintidx,gocyclo // one subcommand dispatch over git flags that execute external programs
func gitSubcommandRunsScript(sub string, rest []string) bool {
	switch sub {
	case "merge", "pull", "rebase", "cherry-pick":
		for _, arg := range rest {
			if arg == "-s" || strings.HasPrefix(arg, "--strategy") {
				return true
			}
		}
	}
	switch sub {
	case "filter-branch", "mergetool", "difftool", "gui", "citool", "instaweb", "send-email",
		"web--browse", "credential", "hook", "help", "p4", "svn", "remote-ext", "remote-fd":
		return true
	case "rebase":
		for _, arg := range rest {
			if gitExecFlag(arg) {
				return true
			}
			if strings.HasPrefix(arg, "--") {
				name := arg
				if idx := strings.Index(name, "="); idx >= 0 {
					name = name[:idx]
				}
				if strings.HasPrefix("--interactive", name) && len(name) >= 3 {
					return true
				}
				continue
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 &&
				(strings.ContainsRune(arg[1:], 'x') || strings.ContainsRune(arg[1:], 'i')) {
				return true
			}
		}
	case "bisect":
		for _, arg := range rest {
			if arg == "run" {
				return true
			}
		}
	case "submodule", "submodule--helper":
		for _, arg := range rest {
			if arg == "foreach" {
				return true
			}
		}
	case "config":
		for _, arg := range rest {
			if gitEditorFlag(arg) {
				return true
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			lower := strings.ToLower(arg)
			key, setting, hasEq := strings.Cut(lower, "=")
			if dangerousGitConfigKey(key) || strings.Contains(arg, "!") || gitConfigValueExecutable(setting) ||
				(!hasEq && gitConfigValueExecutable(arg)) {
				return true
			}
		}
	case "clone":
		for _, arg := range rest {
			if strings.HasPrefix(arg, "--") {
				for _, full := range []string{"--upload-pack", "--config", "--template"} {
					name := arg
					if idx := strings.Index(name, "="); idx >= 0 {
						name = name[:idx]
					}
					if name == full || (len(name) >= 3 && strings.HasPrefix(full, name)) {
						return true
					}
				}
				continue
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 &&
				(strings.ContainsRune(arg[1:], 'u') || strings.ContainsRune(arg[1:], 'c')) {
				return true
			}
		}
	case "grep":
		for _, arg := range rest {
			if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && len(arg) > 1 &&
				strings.ContainsRune(arg[1:], 'O') {
				return true
			}
		}
	case "commit", "tag", "merge", "cherry-pick", "revert", "add":
		for _, arg := range rest {
			if gitEditorFlag(arg) {
				return true
			}
		}
	case "branch":
		for _, arg := range rest {
			if gitEditorFlag(arg) {
				return true
			}
		}
	case "notes":
		for _, arg := range rest {
			if arg == "edit" {
				return true
			}
		}
	}
	for _, arg := range rest {
		if gitExecFlag(arg) {
			return true
		}
	}
	return false
}

func gitEditorFlag(arg string) bool {
	if !strings.HasPrefix(arg, "-") || arg == "-" {
		return false
	}
	if strings.HasPrefix(arg, "--") {
		name := arg
		if idx := strings.Index(name, "="); idx >= 0 {
			name = name[:idx]
		}
		for _, full := range []string{"--edit", "--edit-description"} {
			if name == full || (len(name) >= 3 && strings.HasPrefix(full, name)) {
				return true
			}
		}
		return false
	}
	return strings.ContainsRune(arg[1:], 'e')
}

func gitExecFlag(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return false
	}
	name := arg
	if idx := strings.Index(name, "="); idx >= 0 {
		name = name[:idx]
	}
	for _, full := range []string{"--exec", "--upload-pack", "--receive-pack", "--open-files-in-pager", "--extcmd"} {
		if name == full || (len(name) >= 3 && strings.HasPrefix(full, name)) {
			return true
		}
	}
	return false
}

func hasBraceExpansion(token string) bool {
	open := strings.IndexByte(token, '{')
	if open < 0 {
		return false
	}
	close := strings.IndexByte(token[open:], '}')
	if close < 0 {
		return false
	}
	inner := token[open+1 : open+close]
	return strings.Contains(inner, ",") || strings.Contains(inner, "..")
}

func hasGlobExpansion(token string) bool {
	if strings.ContainsAny(token, "*?") {
		return true
	}
	return strings.Contains(token, "[") && strings.Contains(token, "]")
}

func tokenRunsScript(token string) bool {
	if token == "" {
		return false
	}
	if strings.ContainsAny(token, "<$`") || strings.Contains(token, "__SUBST__") || strings.Contains(token, "__HERESTRING__") {
		return true
	}
	if scriptExtRe.MatchString(token) {
		return true
	}
	if isPathQualifiedNonSystem(token) {
		return true
	}
	b := normalizeInterpreterBase(strings.ToLower(filepath.Base(token)))
	if interpreterWords[b] || runnerWords[b] || b == "xargs" || b == "find" || b == "trap" {
		return true
	}
	if strings.HasPrefix(token, "./") || strings.HasPrefix(token, "../") || strings.HasPrefix(token, "~/") || scriptExtRe.MatchString(token) {
		return true
	}
	return tokensMentionScript(splitShellWords(token))
}

func quoteArgvSegment(tokens []string) string {
	parts := make([]string, len(tokens))
	for i, token := range tokens {
		parts[i] = "'" + strings.ReplaceAll(token, "'", "'\\''") + "'"
	}
	return strings.Join(parts, " ")
}

func xargsPlaceholder(argv []string) string {
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			break
		}
		if arg == "-I" {
			if i+1 < len(argv) {
				return argv[i+1]
			}
			return "{}"
		}
		if arg == "--replace" {
			return "{}"
		}
		if strings.HasPrefix(arg, "--replace=") {
			return strings.TrimPrefix(arg, "--replace=")
		}
		if strings.HasPrefix(arg, "-I") && len(arg) > 2 {
			return arg[2:]
		}
		if strings.HasPrefix(arg, "-i") {
			if len(arg) > 2 {
				return arg[2:]
			}
			return "{}"
		}
	}
	return ""
}

//nolint:gocognit,nestif // one xargs option parser
func xargsCommandIndex(argv []string) (int, bool) {
	shortOperand := "nLIPdEsa"
	shortOptional := "eil"
	shortBool := "0prtx"
	longOperand := map[string]bool{
		"--max-args": true, "--max-procs": true, "--delimiter": true,
		"--max-chars": true, "--arg-file": true, "--process-slot-var": true,
	}
	longOptional := map[string]bool{"--max-lines": true, "--replace": true, "--eof": true}
	longBool := map[string]bool{
		"--null": true, "--verbose": true, "--exit": true, "--interactive": true,
		"--show-limits": true, "--no-run-if-empty": true, "--version": true, "--help": true,
	}
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			if i+1 < len(argv) {
				return i + 1, false
			}
			return -1, false
		}
		if strings.HasPrefix(arg, "--") {
			name := arg
			if idx := strings.Index(name, "="); idx >= 0 {
				name = name[:idx]
			}
			if longOptional[name] {
				continue
			}
			if longOperand[name] {
				if !strings.Contains(arg, "=") {
					if i+1 >= len(argv) {
						return -1, true
					}
					i++
				}
				continue
			}
			if longBool[name] {
				continue
			}
			return -1, true
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			body := arg[1:]
			for j := 0; j < len(body); j++ {
				ch := body[j]
				if strings.ContainsRune(shortOperand, rune(ch)) {
					if j == len(body)-1 {
						if i+1 >= len(argv) {
							return -1, true
						}
						i++
					}
					break
				}
				if strings.ContainsRune(shortOptional, rune(ch)) {
					break
				}
				if strings.ContainsRune(shortBool, rune(ch)) {
					continue
				}
				return -1, true
			}
			continue
		}
		return i, false
	}
	return -1, false
}

//nolint:funlen,gocognit,nestif,maintidx,gocyclo // one command-word dispatch over wrappers, git, interpreters and paths
func argvRunsScript(argv []string, entries []permissiontier.AllowlistEntry, depth int) bool {
	if len(argv) == 0 {
		return false
	}
	word := argv[0]
	if strings.ContainsAny(word, "<$`") || strings.Contains(word, "__SUBST__") || strings.Contains(word, "__HERESTRING__") ||
		hasBraceExpansion(word) || hasGlobExpansion(word) || strings.HasPrefix(word, "=") {
		return true
	}
	if isPathQualifiedNonSystem(word) {
		return true
	}
	base := normalizeInterpreterBase(strings.ToLower(filepath.Base(word)))
	if base == "trap" {
		return true
	}
	if base == "xargs" {
		for _, arg := range argv[1:] {
			if tokenRunsScript(arg) || hasBraceExpansion(arg) || hasGlobExpansion(arg) {
				return true
			}
		}
		idx, failClosed := xargsCommandIndex(argv)
		if failClosed {
			return true
		}
		if idx < 0 {
			return false
		}
		if argv[idx] == "" || strings.HasPrefix(argv[idx], "-") {
			return true
		}
		if depth > 8 {
			return true
		}
		if placeholder := xargsPlaceholder(argv); placeholder != "" {
			for _, arg := range argv[idx:] {
				if strings.Contains(arg, placeholder) {
					return true
				}
			}
		}
		xargsHead := strings.ToLower(filepath.Base(argv[idx]))
		if wrapperWords[xargsHead] || extendedWrappers[xargsHead] {
			return true
		}
		rebuilt, force := rawSegmentArgv(quoteArgvSegment(argv[idx:]))
		if force {
			return true
		}
		if len(rebuilt) == 0 {
			return true
		}
		if strings.ContainsAny(rebuilt[0], " \t\n") {
			return true
		}
		return argvRunsScript(rebuilt, entries, depth+1)
	}
	if base == "eval" || base == "source" || base == "." || base == "fc" || base == "hash" ||
		base == "enable" || base == "emulate" || base == "autoload" || base == "vared" || base == "alias" {
		return true
	}
	if base == "find" {
		for _, arg := range argv[1:] {
			if strings.ContainsAny(arg, "$`") || strings.Contains(arg, "__SUBST__") ||
				strings.Contains(arg, "__HERESTRING__") || hasBraceExpansion(arg) || hasGlobExpansion(arg) {
				return true
			}
			if arg == "-exec" || arg == "-execdir" || arg == "-ok" || arg == "-okdir" {
				return true
			}
		}
		return false
	}
	if runnerWords[base] {
		return true
	}
	if base == "git" {
		for _, arg := range argv[1:] {
			if strings.ContainsAny(arg, "$`") || strings.Contains(arg, "__SUBST__") ||
				strings.Contains(arg, "__HERESTRING__") || hasBraceExpansion(arg) || hasGlobExpansion(arg) ||
				strings.Contains(arg, "::") {
				return true
			}
		}
		sub, rest, configs, failClosed := parseGitGlobal(argv[1:])
		if failClosed {
			return true
		}
		for _, value := range configs {
			if gitConfigExecutable(value) {
				return true
			}
		}
		return gitSubcommandRunsScript(sub, rest)
	}
	if interpreterWords[base] {
		letters := "c"
		switch base {
		case "node", "deno", "bun", "ruby", "tsx", "ts-node", "osascript":
			letters = "e"
			if base == "node" || base == "deno" || base == "bun" {
				letters = "ep"
			}
		case "php":
			letters = "r"
		case "perl":
			letters = "eE"
		}
		if shellWords[base] {
			for _, arg := range argv[1:] {
				if arg == "-i" || arg == "--interactive" || arg == "--rcfile" || arg == "--init-file" ||
					strings.HasPrefix(arg, "--rcfile=") || strings.HasPrefix(arg, "--init-file=") {
					return true
				}
			}
		}
		if base == "python" || base == "python3" {
			for _, arg := range argv[1:] {
				if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && len(arg) > 2 && strings.ContainsRune(arg[1:], 'm') {
					return true
				}
			}
		}
		if attachedInlineProgram(argv, letters, shellWords[base]) {
			return true
		}
		if index := inlineProgramIndex(argv, letters, shellWords[base]); index >= 0 {
			if shellWords[base] && index < len(argv) {
				return !inlineBodySafe(argv[index], entries, depth)
			}
			return true
		}
		rest := argv[1:]
		if len(rest) == 0 {
			return true
		}
		for _, arg := range rest {
			if arg == "-m" || arg == "-" || (shellWords[base] && arg == "-s") || !strings.HasPrefix(arg, "-") {
				return true
			}
		}
		// All-flags interpreter invocation reads its program from stdin.
		return true
	}
	if strings.HasPrefix(word, "/") {
		if scriptExtRe.MatchString(word) {
			return true
		}
		if isShebangScript(word) {
			return true
		}
		return !systemBinaryDir(filepath.Dir(word))
	}
	if strings.Contains(word, "/") {
		return true
	}
	return strings.HasPrefix(word, "./") || strings.HasPrefix(word, "../") || strings.HasPrefix(word, "~/") ||
		scriptExtRe.MatchString(word)
}

func isShebangScript(path string) bool {
	file, err := os.Open(path) // #nosec G304 -- read-only shebang probe of a command word.
	if err != nil {
		return true
	}
	defer file.Close()
	var head [2]byte
	if _, err := file.Read(head[:]); err != nil {
		return true
	}
	return head[0] == '#' && head[1] == '!'
}

func systemBinaryDir(dir string) bool {
	switch dir {
	case "/usr/bin", "/bin", "/usr/sbin", "/sbin":
		return true
	}
	return false
}

//nolint:gocognit,nestif // one inline-program flag scan
func attachedInlineProgram(argv []string, letters string, stopAtOperand bool) bool {
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if stopAtOperand && shellOptionTakesOperand(arg) && i+1 < len(argv) {
			i++
			continue
		}
		if stopAtOperand && arg == "--" {
			return false
		}
		if stopAtOperand && !strings.HasPrefix(arg, "-") {
			return false
		}
		if strings.HasPrefix(arg, "--") {
			name := arg
			if idx := strings.Index(arg, "="); idx >= 0 {
				name = arg[:idx]
				if longInlineOptions[name] {
					return true
				}
			}
			if longInlineOptions[name] && i+1 < len(argv) {
				return true
			}
			continue
		}
		if !strings.HasPrefix(arg, "-") || len(arg) <= 2 {
			continue
		}
		body := arg[1:]
		for j := 0; j < len(body); j++ {
			ch := body[j]
			if (ch < 'A' || ch > 'Z') && (ch < 'a' || ch > 'z') {
				break
			}
			if strings.ContainsRune(letters, rune(ch)) {
				if j < len(body)-1 {
					return true
				}
				continue
			}
		}
	}
	return false
}

func shellOptionTakesOperand(arg string) bool {
	switch arg {
	case "-o", "+o", "-O", "+O", "--rcfile", "--init-file":
		return true
	}
	return false
}

//nolint:gocognit // one inline-program flag scan
func inlineProgramIndex(argv []string, letters string, stopAtOperand bool) int {
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if stopAtOperand && shellOptionTakesOperand(arg) && i+1 < len(argv) {
			i++
			continue
		}
		if stopAtOperand && arg == "--" {
			return -1
		}
		if stopAtOperand && !strings.HasPrefix(arg, "-") {
			return -1
		}
		if strings.HasPrefix(arg, "--") {
			name := arg
			if idx := strings.Index(arg, "="); idx >= 0 {
				name = arg[:idx]
			}
			if longInlineOptions[name] && i+1 < len(argv) {
				return i + 1
			}
			continue
		}
		if shortFlagRe.MatchString(arg) && strings.Contains(letters, string(arg[len(arg)-1])) {
			return i + 1
		}
	}
	return -1
}

func inlineBodySafe(body string, entries []permissiontier.AllowlistEntry, depth int) bool {
	if entries == nil {
		entries = loadAllowlist()
	}
	reading := permissiontier.TierFor("Bash", map[string]any{"command": body}, entries, permissiontier.Context{})
	return reading.Tier == "allowlist" && !runsScriptFileDepth(body, entries, depth+1)
}

func writeQuotedRedirect(buf *strings.Builder, r rune) {
	switch r {
	case '<':
		buf.WriteString(quotedLT)
	case '>':
		buf.WriteString(quotedGT)
	default:
		buf.WriteRune(r)
	}
}

//nolint:gocognit // one quote-aware word splitter
func splitShellWords(segment string) []string {
	var words []string
	var buf strings.Builder
	var quote rune
	inWord := false
	runes := []rune(segment)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch quote {
		case 0:
			switch {
			case r == ' ' || r == '\t' || r == '\n':
				if inWord {
					words = append(words, buf.String())
					buf.Reset()
					inWord = false
				}
			case r == '\'' || r == '"':
				quote = r
				inWord = true
			case r == '\\' && i+1 < len(runes):
				i++
				writeQuotedRedirect(&buf, runes[i])
				inWord = true
			default:
				buf.WriteRune(r)
				inWord = true
			}
		case '\'':
			if r == '\'' {
				quote = 0
			} else {
				writeQuotedRedirect(&buf, r)
			}
		case '"':
			if r == '"' {
				quote = 0
			} else if r == '\\' && i+1 < len(runes) {
				i++
				writeQuotedRedirect(&buf, runes[i])
			} else {
				writeQuotedRedirect(&buf, r)
			}
		}
	}
	if inWord {
		words = append(words, buf.String())
	}
	return words
}
