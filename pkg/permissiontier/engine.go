// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"regexp"
	"strings"
)

var (
	// settingsPattern matches the harness's own permission and execution surface: settings,
	// hooks and installed plugins. Writing any of them changes what runs next.
	settingsPattern = regexp.MustCompile(
		`(^|/)\.claude/(settings(\.local)?\.json$|hooks/|plugins/)|(^|/)\.claude\.json$`)
	// loopVarPattern matches exactly `$VAR` or `${VAR}`.
	loopVarPattern = regexp.MustCompile(`^\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))$`)
	// loopWordUnsafe matches a word that is not a literal program name: an expansion, a glob, a
	// brace list or a substitution.
	loopWordUnsafe = regexp.MustCompile(`[$*?\[\]{}\\()]`)
	// identifierPattern matches a shell variable name.
	identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// shortFlagCluster matches a combined short-flag word such as `-lc`.
	shortFlagCluster = regexp.MustCompile(`^-[A-Za-z]+$`)
	// braceList matches an unquoted `{a,b}` or `{a..b}` after quoting is masked.
	braceList = regexp.MustCompile(`\{[^}]*,[^}]*\}|\{[^}]*\.\.[^}]*\}`)
)

// shells are the shells whose `-c` program this classifier recurses into.
var shells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
}

// noopHeads are shell keywords whose operands still feed the loop body.
var noopHeads = map[string]bool{
	"for": true, "case": true, "esac": true, "fi": true, "done": true, "in": true,
	"select": true, "function": true, "}": true, "]]": true, "[[": true,
}

// interpreters are the programs that take an inline program after `-c` / `-e`.
var interpreters = map[string]bool{
	"python": true, "python3": true, "node": true, "bun": true, "deno": true,
	"ruby": true, "perl": true, "osascript": true,
}

// writeCommands are the commands whose operands are written, not read.
var writeCommands = map[string]bool{
	"cp": true, "mv": true, "tee": true, "uniq": true, "ln": true, "install": true,
	"rsync": true, "chmod": true, "chown": true, "truncate": true, "touch": true,
}

// wrappers run the program named somewhere in their arguments.
var wrappers = map[string]bool{
	"command": true, "builtin": true, "nohup": true, "time": true, "exec": true,
	"nice": true, "caffeinate": true, "timeout": true, "env": true, "xargs": true,
	"stdbuf": true, "ionice": true, "chrt": true, "taskset": true, "watch": true,
	"parallel": true, "flock": true, "unbuffer": true, "script": true, "nsenter": true,
	"setsid": true, "strace": true, "ltrace": true, "chroot": true, "unshare": true,
	"bwrap": true, "firejail": true,
}

// textForm is a literal form scanned in text the splitter does not run as shell.
type textForm struct {
	Form string
	Re   *regexp.Regexp
}

// textForms are scanned in heredoc data and interpreter code. A hit there is treated as the
// form itself — conservative by design: a PR body that QUOTES `gh pr merge` escalates, and
// that is the cheap direction to be wrong in.
var textForms = []textForm{
	{"force-push/ref-delete", regexp.MustCompile(`git\s+push\b[^\n]*\s(--force\b|-f\b|--delete\b|--mirror\b)`)},
	{"merge-to-protected", regexp.MustCompile(`gh\s+(-R\s+\S+\s+)?pr\s+merge\b`)},
	{"prod", regexp.MustCompile(`BRANCH=prod\b|kubectl(nuke|small)?prod\b|nuke-deploy\s+prod\b`)},
	{"secret", regexp.MustCompile(`\.netrc\b|\.ssh/|id_rsa\b|\.aws/credentials|security\s+find-\w*-password|` +
		`\.credentials\.json\b|\.teamvault\.json\b|Library/Keychains|\.claude\.json\b`)},
	{"publish", regexp.MustCompile(`gog\s+(gmail|chat)\b[^\n]*\bsend\b|gh\s+release\s+create\b|` +
		`npm\s+publish\b|docker\s+push\b`)},
	{"live-trade", regexp.MustCompile(`\btrade-(create|close|modify)\b|trading-api-write`)},
	{"own-daemon-install", regexp.MustCompile(
		`\bbrew\s+(install|upgrade|reinstall)\b[^\n]*\b(attention-controller|claude-wrapper)\b`)},
}

// checkArgv is the first operator form found in one argv, or "".
//
// ⚠️ cleanArgv is the SegmentWordsClean view — the same command with redirect
// targets removed by position — and ONLY ownDaemonInstallForm reads it. Every
// other rule keeps argv exactly as on origin/master, redirect targets included.
// globArgv is the maskQuotedBrackets view of argv: the same tokens with quoted brackets
// masked, read only by the glob checks (FilesForm → WholeTreeRead). It may be nil or
// misaligned, in which case the glob checks fall back to argv — fail closed.
func checkArgv(
	env map[string]string, argv []string, cleanArgv []string, globArgv []string,
) (string, error) {
	if form := ProdForm(env, argv); form != "" && !prodReadOnlyAllowed(env, argv, cleanArgv) {
		return form, nil
	}
	if form := DeployForm(env, argv); form != "" {
		return form, nil
	}
	if form := ownDaemonInstallForm(cleanArgv); form != "" {
		return form, nil
	}
	if form, err := GitForm(argv); err != nil || form != "" {
		return form, err
	}
	if form, err := GhForm(argv); err != nil || form != "" {
		return form, err
	}
	if form, err := KubectlForm(argv); err != nil || form != "" {
		return form, err
	}
	if form := TradeForm(argv); form != "" {
		return form, nil
	}
	if form, err := PublishForm(argv); err != nil || form != "" {
		return form, err
	}
	if form := SecretCmdForm(argv); form != "" {
		return form, nil
	}
	if form := filesForm(argv, globArgv); form != "" {
		return form, nil
	}
	return "", nil
}

// scanText returns the first literal operator form in text the splitter does not run as shell.
func scanText(text string) string {
	for _, form := range textForms {
		if form.Re.MatchString(text) {
			return form.Form
		}
	}
	return ""
}

// inlineProgramIndex is the index of the inline-program argument after `-c` (or a combined
// `-lc`, `-ec`, `-Bc`), or -1.
func inlineProgramIndex(argv []string, letters string, longFlags []string) int {
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if containsString(longFlags, arg) {
			return i + 1
		}
		if shortFlagCluster.MatchString(arg) && strings.ContainsRune(letters, rune(arg[len(arg)-1])) {
			return i + 1
		}
	}
	return -1
}

// readsProgramFromStdin reports a shell or ssh invocation whose program comes from stdin.
func readsProgramFromStdin(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	base := path.Base(argv[0])
	if base == "ssh" {
		operands := 0
		for _, arg := range argv[1:] {
			if !strings.HasPrefix(arg, "-") {
				operands++
			}
		}
		return operands <= 1
	}
	if !shells[base] {
		return false
	}
	if inlineProgramIndex(argv, "c", nil) >= 0 {
		return false
	}
	operands := 0
	for _, arg := range argv[1:] {
		if !strings.HasPrefix(arg, "-") {
			operands++
		}
	}
	if operands == 0 {
		return true
	}
	for _, arg := range argv {
		if arg == "-s" {
			return true
		}
	}
	return false
}

// loopBinding is one `for VAR in <literal words>` header in scope.
type loopBinding struct {
	Var   string
	Words []string
}

// loopVar returns the variable name when word is exactly `$VAR` or `${VAR}`, and false otherwise.
func loopVar(word string) (string, bool) {
	match := loopVarPattern.FindStringSubmatch(word)
	if match == nil {
		return "", false
	}
	if match[1] != "" {
		return match[1], true
	}
	return match[2], true
}

// forBinding returns the binding for a `for VAR in <literal words>` header, or nil.
//
// ⚠️ Only a LITERAL word list is resolved. A list carrying `$`, a glob, a brace list or a
// substitution leaves the command word unverifiable — the guard is right to refuse what it
// cannot show.
func forBinding(argv []string) *loopBinding {
	if len(argv) < 4 || argv[2] != "in" {
		return nil
	}
	varName := argv[1]
	if !identifierPattern.MatchString(varName) {
		return nil
	}
	bound := argv[3:]
	if len(bound) > 32 {
		return nil
	}
	for _, word := range bound {
		if word == "" || loopWordUnsafe.MatchString(word) {
			return nil
		}
	}
	return &loopBinding{Var: varName, Words: bound}
}

// loopWords returns the literal word list bound to varName by the innermost enclosing `for`.
func loopWords(loops []loopBinding, varName string) ([]string, bool) {
	for i := len(loops) - 1; i >= 0; i-- {
		if loops[i].Var == varName {
			return loops[i].Words, true
		}
	}
	return nil, false
}

// expandLoopVarSlices resolves every bound loop variable in argv, returning the
// concrete word lists the segment can run. ok is false when argv names no bound
// variable; at most 64 combinations are returned.
func expandLoopVarSlices(argv []string, loops []loopBinding) ([][]string, bool, bool) {
	results := make([][]string, 0, 4)
	found := false
	capped := false
	var walk func(remaining, acc []string)
	walk = func(remaining, acc []string) {
		if len(results) >= 64 {
			capped = true
			return
		}
		if len(remaining) == 0 {
			results = append(results, append([]string{}, acc...))
			return
		}
		tok := remaining[0]
		if name, ok := loopVar(tok); ok {
			if bound, hasBound := loopWords(loops, name); hasBound {
				found = true
				for _, candidate := range bound {
					fields := strings.Fields(candidate)
					if len(fields) == 0 {
						continue
					}
					walk(remaining[1:], append(append([]string{}, acc...), fields...))
				}
				return
			}
		}
		walk(remaining[1:], append(append([]string{}, acc...), tok))
	}
	walk(argv, nil)
	if !found {
		return nil, false, false
	}
	return results, len(results) > 0, capped
}

// unquotedBraceExpansion reports a `{a,b}` that bash would brace-expand — i.e. one outside
// quotes. Quoted and backslash-escaped characters are masked before the match. Fail closed: an
// unterminated quote or trailing backslash cannot be masked reliably, so it reports true.
func unquotedBraceExpansion(segment string) bool {
	var out strings.Builder
	i := 0
	for i < len(segment) {
		c := segment[i]
		switch {
		case c == '\\':
			if i+1 >= len(segment) {
				return true
			}
			out.WriteString("xx")
			i += 2
		case c == '\'':
			k := indexByteFrom(segment, '\'', i+1)
			if k < 0 {
				return true
			}
			out.WriteString(strings.Repeat("x", k+1-i))
			i = k + 1
		case c == '"':
			k, err := skipDouble(segment, i+1)
			if err != nil {
				return true
			}
			out.WriteString(strings.Repeat("x", k-i))
			i = k
		case hasPrefixAt(segment, i, "${"):
			// Bash does not brace-expand inside `${…}`; mask it so its `}` cannot end a list early.
			_, k, err := readBalanced(segment, i+2, '{', '}')
			if err != nil {
				return true
			}
			out.WriteString(strings.Repeat("x", k-i))
			i = k
		default:
			out.WriteByte(c)
			i++
		}
	}
	return braceList.MatchString(out.String())
}

// segmentForm is the first operator form in one segment's argv, or "".
//
// globArgv and rawGlob are the maskQuotedBrackets views of argv and of the pre-strip words
// (splitWords(seg)): the wrapper-suffix loop reads rawGlob, every other glob check reads
// globArgv. A misaligned view falls back to the unmasked words — fail closed.
func segmentForm(
	env map[string]string,
	argv []string,
	cleanArgv []string,
	globArgv []string,
	rawGlob []string,
	seg string,
	depth int,
) (string, error) {
	head := argv[0]
	if rawExpansionUnquoted(seg) {
		return "", unverifiable("an unquoted expansion follows --raw: the shell can split it into more arguments")
	}
	if strings.Contains(head, "$") || strings.Contains(head, "__SUBST__") {
		// `git${IFS}push` hides the program mid-word.
		return "", unverifiable("command word is an expansion: %s", pyRepr(head))
	}
	if head == "eval" || head == "source" || head == "." {
		return "", unverifiable("%s runs text this check cannot see", head)
	}
	if head == "trap" {
		// A trap runs its command string before a later command (`trap 'export GIT_…' DEBUG`),
		// so the string is classified like a command of its own.
		for _, arg := range argv[1:] {
			if form, err := ClassifyBash(arg, depth+1); err != nil || form != "" {
				return form, err
			}
			for _, word := range strings.Fields(arg) {
				if envPattern.MatchString(word) && envVarInjects(strings.SplitN(word, "=", 2)[0]) {
					return "", unverifiable("a trap runs an environment assignment this check cannot track")
				}
			}
		}
	}
	if head == "alias" {
		// An alias is a command text that runs later (`alias git='GIT_CONFIG_PARAMETERS=x git'`),
		// so each definition is classified like a command of its own.
		for _, arg := range argv[1:] {
			if aliasUnverifiable(arg) {
				return "", unverifiable("an alias redefines a program with injected arguments")
			}
			value := arg
			if idx := strings.IndexByte(arg, '='); idx >= 0 {
				value = arg[idx+1:]
			}
			if form, err := ClassifyBash(value, depth+1); err != nil || form != "" {
				return form, err
			}
			for _, word := range strings.Fields(value) {
				if envPattern.MatchString(word) && envVarInjects(strings.SplitN(word, "=", 2)[0]) {
					return "", unverifiable("an alias runs an environment assignment this check cannot track")
				}
			}
		}
	}
	if noopHeads[head] && functionBodyExport(argv[1:]) {
		return "", unverifiable("a function body exports an environment variable this check cannot track")
	}
	if form := ownDaemonExpandedForm(cleanArgv, depth); form != "" {
		return form, nil
	}
	base := path.Base(head)
	if unquotedGlob(seg) {
		if form := ProdForm(env, argv); form != "" && prodReadOnlyAllowed(env, argv, cleanArgv) {
			// A shell glob in the command's own arguments expands after this check: a matching
			// filename can turn into a flag (`-o` `yaml`) or an extra argument, defeating the
			// closed flag list and the secret-operand check.
			return "prod", nil
		}
	}
	if base == "watch" {
		if cmd, ok := watchCommand(argv[1:]); ok {
			// watch runs its command string through `sh -c`, so a quoted `;` or backtick starts
			// another command: classify the string like a command of its own.
			form, err := ClassifyBash(cmd, depth+1)
			if err != nil || form != "" {
				return form, err
			}
			return "", nil
		}
	}
	if shells[base] {
		index := inlineProgramIndex(argv, "c", nil)
		if index >= 0 {
			if index >= len(argv) {
				return "", unverifiable("sh -c with no command")
			}
			form, err := ClassifyBash(argv[index], depth+1)
			if err != nil || form != "" {
				return form, err
			}
			// ⚠️ Deliberately no scan of the OUTER argv after `sh -c '<program>'`. Those tokens
			// become the inner shell's positional parameters, never commands.
			return "", nil
		}
	}
	if interpreters[base] {
		index := inlineProgramIndex(argv, "ce", []string{"--eval"})
		if index >= 0 && index < len(argv) {
			if form := scanText(argv[index]); form != "" {
				return form, nil
			}
		}
	}
	if base == "xargs" {
		rest := make([]string, 0, len(argv))
		for _, arg := range argv[1:] {
			if !strings.HasPrefix(arg, "-") {
				rest = append(rest, arg)
			}
		}
		globRest := rest
		if len(globArgv) == len(argv) {
			globRest = make([]string, 0, len(rest))
			for _, arg := range globArgv[1:] {
				if !strings.HasPrefix(arg, "-") {
					globRest = append(globRest, arg)
				}
			}
		}
		if len(rest) > 0 {
			// The clean view stays the unfiltered xargs argv: filtering flags here
			// would drop `--formula` before the own-daemon view reads it.
			form, err := checkArgv(env, rest, cleanArgv, globRest)
			if err != nil || form != "" {
				return form, err
			}
			if ProdReadOnly(env, rest) {
				// xargs appends words from stdin to the command line, so a read-only prod
				// command under it can pick up extra flags (`-o yaml`, `--raw`, `--server`).
				return "prod", nil
			}
		}
		if cmd, ok := xargsCommand(cleanArgv); ok {
			if form := ownDaemonInstallForm(cmd); form != "" {
				return form, nil
			}
			if form := ownDaemonXargsForm(cmd); form != "" {
				return form, nil
			}
			if form := ownDaemonUnsafeHeadForm(cmd); form != "" {
				return form, nil
			}
		}
	}
	raw, err := splitWords(seg)
	if err != nil {
		return "", err
	}
	if len(rawGlob) != len(raw) {
		rawGlob = raw
	}
	rawClean, err := splitWordsClean(seg)
	if err != nil {
		return "", err
	}
	firstHead := ""
	for _, token := range raw {
		if envPattern.MatchString(token) {
			continue
		}
		firstHead = path.Base(token)
		break
	}
	// The own-daemon view scans wrapper suffixes on its own clean words, so a
	// leading redirect or wrapper option value cannot hide `brew install …` from
	// it while every other rule keeps the master argv above.
	cleanRaw := stripRedirectTokens(rawClean)
	cleanFirstHead := ""
	for _, token := range cleanRaw {
		if envPattern.MatchString(token) {
			continue
		}
		cleanFirstHead = path.Base(token)
		break
	}
	if base == "find" || base == "xargs" || wrappers[base] ||
		(firstHead != "" && wrappers[firstHead]) ||
		(cleanFirstHead != "" && wrappers[cleanFirstHead]) {
		for i := 1; i < len(cleanRaw); i++ {
			if form := ownDaemonInstallForm(cleanRaw[i:]); form != "" {
				return form, nil
			}
			if base != "find" || findExecCommandAt(cleanRaw, i) {
				if form := ownDaemonUnsafeHeadForm(cleanRaw[i:]); form != "" {
					return form, nil
				}
			}
			if cmd, ok := xargsCommand(cleanRaw[i:]); ok {
				if form := ownDaemonInstallForm(cmd); form != "" {
					return form, nil
				}
				if form := ownDaemonXargsForm(cmd); form != "" {
					return form, nil
				}
				if form := ownDaemonUnsafeHeadForm(cmd); form != "" {
					return form, nil
				}
			}
		}
	}
	// A wrapper runs the program named somewhere in its arguments, and an option VALUE can sit
	// where the program is expected, so every suffix is checked. `find`'s action flags are the
	// same shape.
	// `wrappers[base]` is the keyword-stripped head (`then ionice …` — the keyword is removed
	// from argv, so `base` is the wrapper while `firstHead` still names the keyword).
	if base == "find" || wrappers[base] || (firstHead != "" && wrappers[firstHead]) {
		prefixInject := make([]bool, len(raw)+1)
		for i := 0; i < len(raw); i++ {
			prefixInject[i+1] = prefixInject[i] ||
				(envPattern.MatchString(raw[i]) && envVarInjects(strings.SplitN(raw[i], "=", 2)[0]))
		}
		for i := 1; i < len(raw); i++ {
			cleanSuffix := raw[i:]
			if i < len(rawClean) {
				cleanSuffix = rawClean[i:]
			}
			globSuffix := raw[i:]
			if len(rawGlob) == len(raw) {
				globSuffix = rawGlob[i:]
			}
			if prefixInject[i] {
				if form := ProdForm(env, raw[i:]); form != "" {
					// An injecting environment assignment before the suffix (`env -u FOO
					// KUBECONFIG=/tmp/evil kubectlnukeprod get pods`) turns the read-only prod
					// suffix into an injection: it stays prod.
					return form, nil
				}
			}
			if unquotedGlob(seg) {
				if form := ProdForm(env, raw[i:]); form != "" &&
					prodReadOnlyAllowed(env, raw[i:], stripRedirectTokens(cleanSuffix)) {
					// A wrapper suffix that is a read-only prod command carrying an unquoted glob
					// (`ionice kubectlnukeprod get *`) expands after this check too.
					return "prod", nil
				}
			}
			form, err := checkArgv(env, raw[i:], stripRedirectTokens(cleanSuffix), globSuffix)
			if err != nil {
				return "", err
			}
			if form == "" && shells[path.Base(raw[i])] {
				index := inlineProgramIndex(raw[i:], "c", nil)
				if index >= 0 && index < len(raw)-i {
					form, err = ClassifyBash(raw[i+index], depth+1)
					if err != nil {
						return "", err
					}
				}
			}
			if form == "" && (containsAppendingWrapper(raw[:i]) ||
				(base == "find" && strings.Contains(seg, "{}"))) && ProdReadOnly(env, raw[i:]) {
				// xargs, parallel and `find -exec … {}` append arguments at run time (a wrapped
				// `stdbuf -oL xargs …` too), so a read-only prod command under them can pick up
				// extra flags.
				return "prod", nil
			}
			if form != "" {
				return form, nil
			}
		}
	}
	return checkArgv(env, argv, cleanArgv, globArgv)
}

// ClassifyBash returns the first operator form found anywhere in cmd, or "".
//
// A shape the lexer cannot fully take apart returns ErrUnverifiable, which the caller maps to
// the `operator` tier.
func ClassifyBash(cmd string, depth int) (string, error) {
	if depth > 8 {
		return "", unverifiable("substitution nesting too deep")
	}
	if strings.TrimSpace(cmd) == "" {
		return "", nil
	}
	lexed, err := Lex(cmd)
	if err != nil {
		return "", err
	}
	for _, seg := range lexed.Segments {
		if strings.Contains(seg, "__HERESTRING__") {
			// A here-string feeds stdin to a program whose input this check never sees.
			return "", unverifiable("here-string feeds stdin this check cannot see")
		}
	}
	for _, inner := range lexed.Nested {
		form, err := ClassifyBash(inner, depth+1)
		if err != nil || form != "" {
			return form, err
		}
	}
	// A shell (or ssh) that reads its program from stdin — no `-c`, no script file — runs
	// whatever is piped or redirected into it. Every heredoc may be that program, so all of them
	// are split as shell. With no heredoc the input is unseen (`curl … | sh`).
	stdinShell := false
	for _, seg := range lexed.Segments {
		_, argv, _, err := SegmentWords(seg)
		if err != nil {
			return "", err
		}
		if readsProgramFromStdin(argv) {
			stdinShell = true
			break
		}
	}
	if stdinShell && len(lexed.Heredocs) == 0 {
		return "", unverifiable("a shell reads its program from stdin this check cannot see")
	}
	for _, heredoc := range lexed.Heredocs {
		if form := scanText(heredoc.Body); form != "" {
			return form, nil
		}
		if stdinShell {
			form, err := ClassifyBash(heredoc.Body, depth+1)
			if err != nil || form != "" {
				return form, err
			}
			continue
		}
		if !heredoc.Quoted {
			expansions, err := nestedInDouble(heredoc.Body, 0, len(heredoc.Body))
			if err != nil {
				return "", err
			}
			for _, inner := range expansions {
				form, err := ClassifyBash(inner, depth+1)
				if err != nil || form != "" {
					return form, err
				}
			}
		}
	}
	loops := make([]loopBinding, 0, 2)
	for _, seg := range lexed.Segments {
		if rawExpansionUnquoted(seg) {
			// Checked on the original segment: a `$var` loop body is re-quoted by shlexJoin
			// during loop resolution, where a `$Q` would read as quoted.
			return "", unverifiable("an unquoted expansion follows --raw: the shell can split it into more arguments")
		}
		env, argv, writes, err := SegmentWords(seg)
		if err != nil {
			return "", err
		}
		_, cleanArgv, err := SegmentWordsClean(seg)
		if err != nil {
			return "", err
		}
		_, globArgv, _, err := SegmentWords(maskQuotedBrackets(seg))
		if err != nil {
			return "", err
		}
		if split, ok := envSplitString(seg); ok {
			// `env -S '…'` splits the string into words and runs them (with any arguments that
			// follow it): classify it like a command of its own, or a glob/export/alias/trailing
			// flag inside it would be missed. The `env ` prefix lets the env options the split
			// string starts with (`-i`, `--`) be stripped like any other env invocation.
			splitCmd := escapeCommentHashes(split)
			if envSplitNeedsEnvPrefix(split) {
				// The split string starts with env options (`-i`, `--`, possibly after leading
				// whitespace or an assignment): let the env parser strip them before the
				// command word.
				splitCmd = "env " + splitCmd
			}
			if form, err := ClassifyBash(splitCmd, depth+1); err != nil || form != "" {
				return form, err
			}
			if segToks, err := splitWords(seg); err == nil && containsAppendingWrapper(segToks) {
				if splitEnv, splitArgv, _, err := SegmentWords(splitCmd); err == nil &&
					ProdForm(splitEnv, splitArgv) != "" {
					// xargs/parallel append words from stdin to the split-string command: a
					// read-only prod command under them can pick up flags.
					return "prod", nil
				}
			}
		}
		rawGlob, err := splitWords(maskQuotedBrackets(seg))
		if err != nil {
			return "", err
		}
		targets := append([]string{}, writes...)
		if len(argv) > 0 {
			name := path.Base(argv[0])
			sedInPlace := name == "sed"
			if sedInPlace {
				sedInPlace = false
				for _, arg := range argv {
					if strings.HasPrefix(arg, "-i") {
						sedInPlace = true
						break
					}
				}
			}
			if writeCommands[name] || sedInPlace {
				for _, arg := range argv[1:] {
					if !strings.HasPrefix(arg, "-") {
						targets = append(targets, arg)
					}
				}
			}
		}
		for _, target := range targets {
			if settingsPattern.MatchString(target) {
				return "permission-grant", nil
			}
			if secretPathHits(target) {
				return "secret", nil
			}
		}
		if len(argv) == 0 {
			if env["BRANCH"] == "prod" {
				return "prod", nil
			}
			continue
		}
		if unquotedBraceExpansion(seg) {
			return "", unverifiable("brace expansion hides the real argument")
		}
		head := argv[0]
		if isEnvExport(head, argv[1:]) {
			return "", unverifiable("an export sets an environment variable this check cannot track")
		}
		if noopHeads[head] {
			form := ProdForm(env, argv[1:])
			if form == "" {
				for _, arg := range argv[1:] {
					if secretPathHits(arg) {
						form = "secret"
						break
					}
				}
			}
			if form != "" {
				return form, nil
			}
			if functionBodyExport(argv[1:]) {
				// `function f { export GIT_CONFIG_PARAMETERS=…; }; f; git …` — the keyword is the
				// head, so isEnvExport never sees the `export` word inside the body.
				return "", unverifiable("a function body exports an environment variable this check cannot track")
			}
			if head == "for" {
				if binding := forBinding(argv); binding != nil {
					loops = append(loops, *binding)
				}
			} else if head == "done" && len(loops) > 0 {
				loops = loops[:len(loops)-1]
			}
			continue
		}
		// A `for w in <literal words>` loop is resolved to the concrete programs it can run, so
		// a read-only body is classified by what it runs instead of being refused as an expansion.
		if varName, ok := loopVar(head); ok && len(loops) > 0 {
			if bound, found := loopWords(loops, varName); found {
				for _, candidate := range bound {
					// An UNQUOTED `$var` is field-split by the shell, so a bound word carrying
					// whitespace runs several words.
					fields := strings.Fields(candidate)
					if len(fields) == 0 {
						continue
					}
					// The bound word is the original command text: check it before shlexJoin
					// re-quotes it (a re-quoted `$Q` would read as quoted and pass).
					if rawExpansionUnquoted(candidate) {
						return "", unverifiable("an unquoted expansion follows --raw: the shell can split it into more arguments")
					}
					// The body keeps its own quoting: a bound word carrying `--raw` followed by an
					// unquoted `$Q` in the body word-splits when the loop runs
					// (`for c in "kubectl … --raw"; do $c /api/…?query=$Q; done`), though shlexJoin
					// re-quotes the body before segmentForm sees it.
					if rawExpansionUnquoted(candidate + " " + shellWordRest(seg)) {
						return "", unverifiable("an unquoted expansion follows --raw: the shell can split it into more arguments")
					}
					// The resolved fields go back through SegmentWords, or a wrapper or env prefix
					// hides the real program.
					resolvedSeg := shlexJoin(append(append([]string{}, fields...), argv[1:]...))
					env2, argv2, _, err := SegmentWords(resolvedSeg)
					if err != nil {
						return "", err
					}
					if len(argv2) == 0 {
						continue
					}
					if isEnvExport(argv2[0], argv2[1:]) {
						return "", unverifiable("an export sets an environment variable this check cannot track")
					}
					cleanBase := []string{}
					if len(cleanArgv) > 1 {
						cleanBase = cleanArgv[1:]
					}
					cleanResolvedSeg := shlexJoin(append(append([]string{}, fields...), cleanBase...))
					_, cleanArgv2, err := SegmentWordsClean(cleanResolvedSeg)
					if err != nil {
						return "", err
					}
					// The loop bound words were re-quoted by shlexJoin, so their original quoting
					// is gone: keep the unmasked words as the glob views — fail closed, a bracket
					// stays a glob. A wrapper/find suffix must not read a masked view derived
					// from the re-quoted resolvedSeg (measured 2027-01-02:
					// `for c in find; do $c . -name x -exec cat .[a-z]etrc \; ; done` dropped
					// to manager when rawGlob was masked from the re-quoted text).
					rawResolved, err := splitWords(resolvedSeg)
					if err != nil {
						return "", err
					}
					mergedEnv := mergeEnv(env, env2)
					if (unquotedGlob(seg) || strings.ContainsAny(candidate, "*?[")) &&
						ProdForm(mergedEnv, argv2) != "" && prodReadOnlyAllowed(mergedEnv, argv2, cleanArgv2) {
						// A glob in the loop body or in the bound word expands when `$var` is
						// field-split: the resolved command can pick up flag-like words.
						return "prod", nil
					}
					form, err := segmentForm(
						mergedEnv, argv2, cleanArgv2, argv2, rawResolved, resolvedSeg, depth,
					)
					if err != nil || form != "" {
						return form, err
					}
				}
				continue
			}
		}
		if len(loops) > 0 {
			if resolved, ok, capped := expandLoopVarSlices(cleanArgv, loops); ok {
				if capped {
					return "", unverifiable("loop expansion exceeds 64 combinations")
				}
				for _, words := range resolved {
					if form := ownDaemonExpandedForm(words, depth); form != "" {
						return form, nil
					}
				}
			}
		}
		form, err := segmentForm(env, argv, cleanArgv, globArgv, rawGlob, seg, depth)
		if err != nil || form != "" {
			return form, err
		}
	}
	return "", nil
}

// mergeEnv overlays overlay onto base.
func mergeEnv(base, overlay map[string]string) map[string]string {
	merged := make(map[string]string, len(base)+len(overlay))
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range overlay {
		merged[key] = value
	}
	return merged
}

// shlexJoin is `' '.join(shlex.quote(word) …)`.
func shlexJoin(words []string) string {
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		quoted = append(quoted, shellQuote(word))
	}
	return strings.Join(quoted, " ")
}

// shellQuote is `shlex.quote`.
func shellQuote(word string) string {
	if word == "" {
		return "''"
	}
	safe := true
	for _, ch := range word {
		if !isShellSafe(ch) {
			safe = false
			break
		}
	}
	if safe {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'"
}

// isShellSafe reports a character shlex.quote leaves unquoted.
func isShellSafe(ch rune) bool {
	return ch == '_' || ch == '@' || ch == '%' || ch == '+' || ch == '=' || ch == ':' ||
		ch == ',' || ch == '.' || ch == '/' || ch == '-' ||
		(ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

// pyRepr renders a Python-style string repr for a refusal message.
func pyRepr(s string) string {
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"`
	}
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `'`, `\'`)
	return "'" + escaped + "'"
}

// reasonOf returns the refusal reason behind an error, without the sentinel's wrapper.
func reasonOf(err error) string {
	if typed, ok := err.(*UnverifiableError); ok {
		return typed.Reason
	}
	return err.Error()
}
