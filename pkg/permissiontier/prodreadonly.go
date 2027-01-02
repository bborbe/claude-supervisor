// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"regexp"
	"strings"
)

// The operator's limit of 2027-01-02, narrowed by the operator decision of 2027-01-02 15:12:
// a manager may answer only plainly written read commands on nuke prod — kubectl get, logs,
// top, version and api-resources, and read-only git in the *-prod checkouts — also joined by
// pipes, && or ;. Not describe, loops, wrappers, aliases, variables, unquoted globs or
// redirects other than 2>&1 and 2>/dev/null: every other form keeps the grade it has on master.

var (
	// nukeProdWrapper is the one prod-cluster wrapper the read-only rule covers.
	nukeProdWrapper = "kubectlnukeprod"

	// kubectlReadOnlyVerbs are the kubectl verbs that only read on nuke prod. `describe` is
	// not here: it can print literal env values and last-applied-configuration annotations.
	kubectlReadOnlyVerbs = map[string]bool{
		"get": true, "logs": true, "top": true, "version": true, "api-resources": true,
	}

	// kubectlReadOnlyOutputs are the only `-o` / `--output` values the read-only rule allows.
	kubectlReadOnlyOutputs = map[string]bool{"wide": true, "name": true}

	// prometheusRawPath matches the `get --raw` path the read-only rule allows: a GET through
	// the API server's service or pod proxy to the Prometheus query or rules API.
	prometheusRawPath = regexp.MustCompile(
		`^/api/v1/namespaces/[a-z0-9][a-z0-9-]*/(services|pods)/(prometheus|victoriametrics)(-[a-z0-9]+)*(:[0-9]+)?/proxy/api/v1/(query|query_range|series|labels|label/[A-Za-z_][A-Za-z0-9_]*/values|rules|alerts)$`)

	// kubectlReadOnlyValueFlags are the kubectl flags that take a value and are accepted on the
	// read-only prod path. A flag outside the value and boolean sets is refused.
	kubectlReadOnlyValueFlags = map[string]bool{
		"-n": true, "--namespace": true, "-o": true, "--output": true,
		"-l": true, "--selector": true, "-c": true, "--container": true,
		"--request-timeout": true,
		"--field-selector":  true, "--sort-by": true, "--tail": true, "--since": true,
		"--since-time": true, "--limit-bytes": true, "--max-log-requests": true,
		"--pod-running-timeout": true, "--chunk-size": true,
		"--raw": true,
		"--verbs": true, "--api-group": true, "--categories": true,
	}

	// kubectlReadOnlyBoolFlags are the boolean kubectl flags accepted on the read-only prod path.
	kubectlReadOnlyBoolFlags = map[string]bool{
		"-A": true, "--all-namespaces": true, "--show-labels": true, "--no-headers": true,
		"--ignore-not-found": true, "-w": true, "--watch": true, "--watch-only": true,
		"--show-kind": true, "--show-managed-fields": true, "--timestamps": true,
		"--previous": true, "-p": true, "--containers": true,
		"--namespaced": true, "--client": true, "--short": true,
	}

	// gitReadOnlySubcommands are the git subcommands the prod-checkout rule allows: metadata
	// only. `show`, `diff` and `blame` print file contents and stay operator.
	gitReadOnlySubcommands = map[string]bool{
		"status": true, "log": true, "branch": true,
		"rev-parse": true, "describe": true, "ls-files": true,
	}

	// gitLogContentFlags are the `git log` flags that print file contents.
	gitLogContentFlags = []string{
		"-p", "-u", "--patch", "--patch-with-raw", "--patch-with-stat", "--cc", "--raw",
		"--combined", "--remerge-diff", "--diff-merges", "--full-diff",
		"--unified", "--binary", "--check",
		"--word-diff", "--color-words", "--ext-diff", "--textconv", "-S", "-G", "-L",
	}

	// gitBranchListingFlags are the `git branch` flags that only decorate a listing.
	gitBranchListingFlags = map[string]bool{
		"-a": true, "--all": true, "-r": true, "--remotes": true, "-v": true, "-vv": true,
		"--verbose": true, "--no-color": true, "--color": true, "--no-column": true,
		"--no-abbrev": true, "--abbrev": true,
	}

	// gitReadOnlyForcingFlags put `git branch` in listing mode.
	gitReadOnlyForcingFlags = []string{
		"--list", "-l", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at",
		"--show-current",
	}

	// gitStatusLongFlags are the `git status` long flags that print only working-tree metadata.
	gitStatusLongFlags = map[string]bool{
		"--short": true, "--branch": true, "--porcelain": true, "--long": true,
		"--untracked-files": true, "--ignored": true, "--ignore-submodules": true,
		"--no-renames": true, "--renames": true, "--find-renames": true, "--find-copies": true,
		"--ahead-behind": true, "--no-ahead-behind": true, "--show-stash": true,
		"--column": true, "--no-column": true, "--color": true, "--no-color": true,
	}

	// gitStatusLongFlagPrefixes are the value-carrying forms of the metadata flags above.
	gitStatusLongFlagPrefixes = []string{
		"--porcelain=", "--untracked-files=", "--ignored=", "--ignore-submodules=",
		"--color=", "--column=", "--find-renames=", "--find-copies=",
	}
)

// prodReadOnlyFilters are the plain filters a read-only prod command may be piped or chained
// into. None of them can write a file or start a program. Any other segment (alias, trap,
// export, a function, cd, sort, uniq, date, …) keeps the command at its master grade.
var prodReadOnlyFilters = map[string]bool{
	"head": true, "tail": true, "grep": true, "wc": true,
	"cut": true, "tr": true, "echo": true,
}

// prodReadOnlyCommand reports whether the whole command is a read-only prod command the
// operator's limit of 2027-01-02 lets a manager answer: every segment is either a plainly
// written read-only prod command or a plain filter from the closed list that master grades
// manager, and at least one segment is a read-only prod command.
func prodReadOnlyCommand(segments []string) bool {
	if len(segments) == 0 {
		return false
	}
	prodReads := 0
	for _, seg := range segments {
		env, argv, _, err := SegmentWords(seg)
		if err != nil {
			return false
		}
		if prodReadOnlySegment(seg, env, argv) {
			prodReads++
			continue
		}
		if !plainFilterSegment(seg, env, argv) {
			return false
		}
	}
	return prodReads > 0
}

// plainFilterSegment reports whether one segment is a plain filter from the closed list that
// master grades manager (a filter naming a prod path or a secret is not a plain filter).
func plainFilterSegment(seg string, env map[string]string, argv []string) bool {
	if len(env) > 0 || len(argv) == 0 {
		return false
	}
	if !plainSegmentText(seg) {
		return false
	}
	toks, err := splitWords(seg)
	if err != nil || len(toks) == 0 || !prodReadOnlyFilters[toks[0]] {
		return false
	}
	_, cleanArgv, err := SegmentWordsClean(seg)
	if err != nil {
		return false
	}
	_, globArgv, _, err := SegmentWords(maskQuotedBrackets(seg))
	if err != nil {
		return false
	}
	rawGlob, err := splitWords(maskQuotedBrackets(seg))
	if err != nil {
		return false
	}
	form, err := segmentForm(env, argv, cleanArgv, globArgv, rawGlob, seg, 0)
	return err == nil && form == ""
}

// segmentArgNamesSecret reports whether any argument after the command word names a credential
// path (directly or as a glob).
func segmentArgNamesSecret(argv []string) bool {
	for _, arg := range argv[1:] {
		if secretPathHits(arg) || GlobHitsSecret(arg) {
			return true
		}
	}
	return false
}

// prodReadOnlySegment reports whether one segment is a plainly written read-only command on
// nuke prod that the operator's limit of 2027-01-02 lets a manager answer. Every other shape
// returns false and keeps the grade it has on master.
func prodReadOnlySegment(seg string, env map[string]string, argv []string) bool {
	if len(env) > 0 || len(argv) == 0 {
		return false
	}
	if !plainSegmentText(seg) {
		return false
	}
	toks, err := splitWords(seg)
	if err != nil || len(toks) == 0 {
		return false
	}
	// No wrapper, keyword, alias, function or env prefix: the first word is the command.
	switch toks[0] {
	case nukeProdWrapper:
		return nukeProdReadOnlyKubectl(argv)
	case "git":
		return prodCheckoutReadOnlyGit(argv)
	}
	return false
}

// plainSegmentText reports whether seg is plainly written: no variable or substitution, only
// allowed literal characters outside quotes, and only the two allowed redirects, spelled
// unquoted (`2>&1`, `2>/dev/null`).
func plainSegmentText(seg string) bool {
	if strings.ContainsAny(seg, "$`") || strings.Contains(seg, "__SUBST__") {
		return false
	}
	if !plainReadOnlyText(seg) {
		return false
	}
	for _, tok := range rawShellWords(seg) {
		if !strings.ContainsAny(tok, "<>&") {
			continue
		}
		if tok != "2>&1" && tok != "2>/dev/null" {
			return false
		}
	}
	return true
}

// rawShellWords splits seg on whitespace respecting quotes, keeping the quote characters in the
// token text, so a quoted redirect (`2>"&1"`) is not read as the bare operator `2>&1`.
func rawShellWords(seg string) []string {
	var words []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if quote != 0 {
			cur.WriteByte(c)
			if quote == '"' && c == '\\' && i+1 < len(seg) {
				i++
				cur.WriteByte(seg[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case ' ', '\t':
			flush()
		case '\'', '"':
			quote = c
			cur.WriteByte(c)
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return words
}

// plainReadOnlyText reports whether the segment is a plainly written command: outside quotes
// only letters, digits, spaces and the few characters the allowed commands need (`- _ . / :
// = , @ % +` and `>`/`&` for the two allowed redirects). Everything else — `{ } ~ ! # ( ) *
// ? [ ]`, a backslash, a semicolon — refuses it. Inside quotes any character is literal; inside
// double quotes a backslash escapes the next character.
func plainReadOnlyText(seg string) bool {
	var quote byte
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if quote != 0 {
			if quote == '"' && c == '\\' && i+1 < len(seg) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			quote = c
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == ' ', c == '\t', c == '-', c == '_', c == '.', c == '/', c == ':', c == '=',
			c == ',', c == '@', c == '%', c == '+', c == '>', c == '&':
		default:
			return false
		}
	}
	return quote == 0
}

// nukeProdReadOnlyKubectl reports whether a `kubectlnukeprod` invocation only reads.
func nukeProdReadOnlyKubectl(argv []string) bool {
	args := argv[1:]
	if segmentArgNamesSecret(argv) {
		return false
	}
	verb := kubectlVerbGuess(args)
	if verb == "" || !kubectlReadOnlyVerbs[verb] {
		return false
	}
	positional := make([]string, 0, len(args))
	outputs := make([]string, 0, 2)
	rawValue, rawSeen := "", false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		name, value, attached := kubectlFlag(arg)
		// `-f` is `--follow` (boolean) on `logs` and `--filename` (value) elsewhere: refused.
		if name == "-f" || name == "--filename" || name == "--follow" {
			if verb == "logs" && !attached && (name == "-f" || name == "--follow") {
				continue
			}
			return false
		}
		if name == "--raw" {
			if rawSeen {
				return false
			}
			rawSeen = true
			if attached {
				rawValue = value
				continue
			}
			if i+1 >= len(args) {
				return false
			}
			rawValue = args[i+1]
			i++
			continue
		}
		if kubectlReadOnlyBoolFlags[name] && !attached {
			continue
		}
		if !kubectlReadOnlyValueFlags[name] {
			return false
		}
		if !attached {
			if i+1 >= len(args) {
				return false
			}
			value = args[i+1]
			i++
		}
		if name == "-o" || name == "--output" {
			outputs = append(outputs, value)
		}
	}
	if len(positional) == 0 || positional[0] != verb {
		return false
	}
	if rawSeen && (verb != "get" || !prometheusRawAllowed(rawValue)) {
		return false
	}
	for _, operand := range positional[1:] {
		if kubectlOperandNamesSecret(operand) {
			return false
		}
	}
	for _, output := range outputs {
		if !kubectlReadOnlyOutputs[output] {
			return false
		}
	}
	return true
}

// kubectlVerbGuess returns the first positional word of a kubectl argv, skipping the values of
// known value flags. A flag before the verb that is not a known value flag refuses the guess:
// its meaning depends on the verb and could shift the verb position (`-p logs patch …`).
func kubectlVerbGuess(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return arg
		}
		name, _, attached := kubectlFlag(arg)
		if !kubectlReadOnlyValueFlags[name] {
			return ""
		}
		if !attached {
			i++
		}
	}
	return ""
}

// kubectlFlag splits one flag word into its name and an attached value (`-o=wide`, `-owide`,
// `--output=wide`).
func kubectlFlag(arg string) (string, string, bool) {
	if strings.HasPrefix(arg, "--") {
		if idx := strings.IndexByte(arg, '='); idx >= 0 {
			return arg[:idx], arg[idx+1:], true
		}
		return arg, "", false
	}
	if len(arg) > 2 {
		return arg[:2], arg[2:], true
	}
	return arg, "", false
}

// kubectlOperandNamesSecret reports whether a kubectl operand names a secret (`secret`,
// `secrets`, `secret/x`, `secrets/x`, `secrets.v1`, comma lists like `pods,secrets`).
func kubectlOperandNamesSecret(operand string) bool {
	lower := strings.ToLower(operand)
	for _, part := range strings.Split(lower, ",") {
		part = strings.TrimSpace(part)
		if part == "secret" || part == "secrets" ||
			strings.HasPrefix(part, "secret/") || strings.HasPrefix(part, "secrets/") ||
			strings.HasPrefix(part, "secret.") || strings.HasPrefix(part, "secrets.") {
			return true
		}
	}
	return false
}

// prometheusRawAllowed reports whether a `--raw` path is a GET of the Prometheus query or rules
// API. The query string is split off first: the path must match literally.
func prometheusRawAllowed(raw string) bool {
	pathPart := raw
	if idx := strings.IndexByte(raw, '?'); idx >= 0 {
		pathPart = raw[:idx]
	}
	return prometheusRawPath.MatchString(pathPart)
}

// prodCheckoutReadOnlyGit reports whether a git invocation is a read-only command in a `*-prod`
// checkout. The prod form must come from the value of git's `-C` global option; an operand or
// any other argument naming a prod path does not name the checkout.
func prodCheckoutReadOnlyGit(argv []string) bool {
	inProd := false
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if arg == "-C" {
			if i+1 < len(argv) && prodPath.MatchString(argv[i+1]) {
				inProd = true
			}
			i++
			continue
		}
		if arg == "--namespace" || arg == "--attr-source" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		// The subcommand and its operands carry no checkout path.
		break
	}
	if !inProd {
		return false
	}
	return gitReadOnlyInvocation(argv)
}

// gitReadOnlyInvocation reports whether a git invocation is provably read-only: a read-only
// subcommand, no config-injecting global option, no write-capable flag, no expansion and no
// credential path (including behind a `<rev>:` object prefix, `HEAD:.env`).
func gitReadOnlyInvocation(argv []string) bool {
	for _, arg := range argv[1:] {
		if strings.Contains(arg, "$") || strings.Contains(arg, "__SUBST__") {
			return false
		}
		if gitArgSecretHits(arg) {
			return false
		}
	}
	i := 1
	for i < len(argv) && strings.HasPrefix(argv[i], "-") {
		arg := argv[i]
		switch {
		case arg == "-C" || arg == "--namespace":
			// Only -C names the checkout (`--git-dir` and `--work-tree` are refused).
			if i+1 >= len(argv) {
				return false
			}
			i += 2
		case strings.HasPrefix(arg, "--namespace="):
			i++
		case arg == "--no-pager" || arg == "-P" || arg == "--paginate" ||
			arg == "--no-optional-locks" || arg == "--literal-pathspecs" ||
			arg == "--glob-pathspecs" || arg == "--noglob-pathspecs" ||
			arg == "--icase-pathspecs" || arg == "--no-replace-objects" ||
			arg == "--no-lazy-fetch":
			i++
		default:
			return false
		}
	}
	if i >= len(argv) {
		return false
	}
	sub := argv[i]
	args := argv[i+1:]
	if !gitReadOnlySubcommands[sub] {
		return false
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "--output") {
			return false
		}
	}
	if sub == "branch" {
		return branchListingOnly(args)
	}
	if sub == "log" {
		return logMetadataOnly(args)
	}
	if sub == "status" {
		return statusMetadataOnly(args)
	}
	for _, arg := range args {
		if arg == "--ext-diff" || arg == "--textconv" {
			return false
		}
	}
	return true
}

// logMetadataOnly reports whether `git log` args print no file contents: a patch, pickaxe,
// word-diff or signature flag would show content or run gpg.program.
func logMetadataOnly(args []string) bool {
	for _, arg := range args {
		if arg == "--show-signature" || strings.HasPrefix(arg, "--show-signature=") ||
			strings.Contains(arg, "%G") {
			return false
		}
		if strings.HasPrefix(arg, "--") {
			for _, flag := range gitLogContentFlags {
				if strings.HasPrefix(flag, "--") &&
					(arg == flag || strings.HasPrefix(arg, flag+"=") || strings.HasPrefix(arg, flag)) {
					return false
				}
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			if strings.ContainsAny(arg[1:], "puUSGLmc") {
				return false
			}
		}
	}
	return true
}

// statusMetadataOnly reports whether `git status` args print only the working-tree state:
// `-v` / `--verbose` prints the diff of the changes, so it stays operator.
func statusMetadataOnly(args []string) bool {
	for _, arg := range args {
		if arg == "-u" || arg == "-uno" || arg == "-unormal" || arg == "-uall" {
			continue
		}
		if strings.HasPrefix(arg, "--") {
			if gitStatusLongFlags[arg] || hasAnyPrefix(arg, gitStatusLongFlagPrefixes) {
				continue
			}
			return false
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			for _, r := range arg[1:] {
				if !strings.ContainsRune("sbzM", r) {
					return false
				}
			}
			continue
		}
	}
	return true
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// gitArgSecretHits reports whether a git argument names a credential path, directly or behind a
// `<rev>:` object prefix (`HEAD:.env`, `:.env`, `HEAD:keys/id_rsa`).
func gitArgSecretHits(arg string) bool {
	if secretPathHits(arg) || GlobHitsSecret(arg) {
		return true
	}
	if idx := strings.IndexByte(arg, ':'); idx >= 0 {
		rest := arg[idx+1:]
		if secretPathHits(rest) || GlobHitsSecret(rest) {
			return true
		}
	}
	return false
}

// branchListingOnly reports whether `git branch` args put it in listing mode, so it cannot
// create, rename, copy, delete or set an upstream.
func branchListingOnly(args []string) bool {
	forcing := false
	operand := false
	for _, arg := range args {
		if containsString(gitReadOnlyForcingFlags, arg) {
			forcing = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if !gitBranchListingFlags[arg] && !strings.HasPrefix(arg, "--color=") &&
				!strings.HasPrefix(arg, "--sort=") && !strings.HasPrefix(arg, "--format=") &&
				!strings.HasPrefix(arg, "--column=") && !strings.HasPrefix(arg, "--abbrev=") {
				return false
			}
			continue
		}
		operand = true
	}
	return forcing || !operand
}
