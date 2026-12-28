// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// FlagWrite is one vault-cli call in a command that changes a page's flag.
type FlagWrite struct {
	// Globals are the --vault and --config arguments of the call.
	Globals []string
	// Kind is task, goal or topic.
	Kind string
	// Page is the page name.
	Page string
	// By is the --by value of a call that sets the flag.
	By string
	// AsOperator marks a call that sets the flag in the operator's name.
	AsOperator bool
	// Unresolved marks a call that may write a flag but whose page, field, value,
	// program or shell string the command does not spell out.
	Unresolved bool
}

// vaultCLI is the program whose calls are read.
const vaultCLI = "vault-cli"

// unknownWord stands for a shell word whose value is not written in the command.
const unknownWord = "\x00"

// flagWriteMaxDepth bounds how deep shell strings are followed. A write nested
// deeper is refused, never skipped.
const flagWriteMaxDepth = 3

// FlagWrites returns the calls in command that change a page's flag. It decides on
// the parsed tree, so a command that only mentions such a call returns none. A
// command the shell cannot parse never runs and returns none. Anything the parser
// cannot read that could hide a flag write comes back Unresolved, so the caller
// refuses it instead of letting it pass.
func FlagWrites(command string) []FlagWrite {
	return flagWrites(command, 0)
}

func flagWrites(command string, depth int) []FlagWrite {
	if depth > flagWriteMaxDepth {
		return []FlagWrite{{Unresolved: true}}
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).
		Parse(strings.NewReader(command), "")
	if err != nil {
		// Shell syntax the bash parser rejects (zsh forms such as `${=x}`) would
		// otherwise pass unread. A command that still names vault-cli and a flag
		// once quotes and backslashes are dropped is refused.
		if dequotedMentionsFlagWrite(command) {
			return []FlagWrite{{Unresolved: true}}
		}
		return nil
	}
	values := map[string]string{}
	var stack []map[string]string
	var writes []FlagWrite
	syntax.Walk(file, func(node syntax.Node) bool {
		if node == nil {
			if n := len(stack); n > 0 {
				if saved := stack[n-1]; saved != nil {
					values = saved
				}
				stack = stack[:n-1]
			}
			return true
		}
		var saved map[string]string
		if _, isFunc := node.(*syntax.FuncDecl); isFunc {
			// A function body runs later, under values the definition site does not
			// know: every variable it does not set itself is unknown.
			saved = values
			values = map[string]string{}
		}
		stack = append(stack, saved)
		switch typed := node.(type) {
		case *syntax.Assign:
			if typed == nil || typed.Name == nil {
				return true
			}
			value := unknownWord
			if typed.Value != nil && !typed.Append {
				value = wordValue(typed.Value, values)
			}
			if known, seen := values[typed.Name.Value]; seen && known != value {
				value = unknownWord
			}
			values[typed.Name.Value] = value
		case *syntax.WordIter:
			if typed != nil && typed.Name != nil {
				values[typed.Name.Value] = unknownWord
			}
		case *syntax.Stmt:
			if typed != nil && stmtFeedsShellStdin(typed, values) {
				writes = append(writes, FlagWrite{Unresolved: true})
			}
		case *syntax.CallExpr:
			if typed == nil || len(typed.Args) == 0 {
				return true
			}
			words := make([]string, 0, len(typed.Args))
			for _, arg := range typed.Args {
				words = append(words, wordValue(arg, values))
			}
			writes = append(writes, callWrites(words, depth)...)
		}
		return true
	})
	return writes
}

// wordValue returns the text the shell passes for word, or unknownWord.
func wordValue(word *syntax.Word, values map[string]string) string {
	if word == nil {
		return unknownWord
	}
	return partsValue(word.Parts, values, false)
}

func partsValue(parts []syntax.WordPart, values map[string]string, quoted bool) string {
	var out strings.Builder
	for _, part := range parts {
		text := unknownWord
		switch typed := part.(type) {
		case *syntax.Lit:
			if !quoted && strings.ContainsAny(typed.Value, "{}") {
				// Brace expansion (`{flag,flag}`, `{a..b}`) is done by the shell, not
				// the parser: an unquoted word with braces could stand for anything.
				return unknownWord
			}
			text = unescape(typed.Value, quoted)
		case *syntax.SglQuoted:
			if !typed.Dollar {
				text = typed.Value
			}
		case *syntax.DblQuoted:
			text = partsValue(typed.Parts, values, true)
		case *syntax.ParamExp:
			if value, ok := values[plainParameter(typed)]; ok {
				text = value
			}
		}
		if text == unknownWord {
			return unknownWord
		}
		out.WriteString(text)
	}
	return out.String()
}

// plainParameter returns the name in `$name` or `${name}`, or "" for any other form.
func plainParameter(expansion *syntax.ParamExp) string {
	if expansion == nil || expansion.Param == nil || expansion.Excl || expansion.Length ||
		expansion.Width || expansion.Index != nil || expansion.Slice != nil ||
		expansion.Repl != nil || expansion.Exp != nil || expansion.Names != 0 {
		return ""
	}
	return expansion.Param.Value
}

// unescape removes the backslashes the shell removes. Inside double quotes only
// some characters can be escaped.
func unescape(text string, quoted bool) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) {
			next := text[i+1]
			if !quoted || strings.IndexByte("$`\"\\\n", next) >= 0 {
				i++
				if next != '\n' {
					out.WriteByte(next)
				}
				continue
			}
		}
		out.WriteByte(text[i])
	}
	return out.String()
}

// shellPrograms are the shells whose command strings and stdin this parser reads.
var shellPrograms = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "ash": true,
	"fish": true, "csh": true, "tcsh": true, "mksh": true,
}

// vaultCLIWord matches vault-cli as a program name, not the tail of teamvault-cli.
var vaultCLIWord = regexp.MustCompile(`(^|[^A-Za-z0-9_-])vault-cli([^A-Za-z0-9_-]|$)`)

// dequotedMentionsFlagWrite reports a command the parser could not read that still
// names vault-cli and a flag once quotes and backslashes are dropped.
func dequotedMentionsFlagWrite(command string) bool {
	var out strings.Builder
	for i := 0; i < len(command); i++ {
		switch command[i] {
		case '\'', '"', '\\':
			continue
		}
		out.WriteByte(command[i])
	}
	text := out.String()
	return vaultCLIWord.MatchString(text) && strings.Contains(text, "flag")
}

// stmtFeedsShellStdin reports a shell whose script arrives on stdin (a heredoc or a
// redirection) instead of a `-c` string, so its content cannot be read.
func stmtFeedsShellStdin(stmt *syntax.Stmt, values map[string]string) bool {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || call == nil || len(call.Args) == 0 {
		return false
	}
	words := make([]string, 0, len(call.Args))
	for _, arg := range call.Args {
		words = append(words, wordValue(arg, values))
	}
	u := unwrap(words)
	if u.index < 0 || u.index >= len(words) || !shellPrograms[path.Base(words[u.index])] {
		return false
	}
	// A `-c` string or a script operand is the script; stdin is only data then.
	// A shell with neither (or with `-s`) reads its script from stdin.
	for _, w := range words[u.index+1:] {
		if w == "-s" || w == "--" {
			break
		}
		if strings.HasPrefix(w, "-") {
			if hasCommandFlag(w) {
				return false
			}
			continue
		}
		return false
	}
	for _, redir := range stmt.Redirs {
		if redir == nil {
			continue
		}
		switch redir.Op {
		case syntax.Hdoc, syntax.DashHdoc, syntax.RdrIn, syntax.RdrInOut, syntax.WordHdoc:
			return true
		}
	}
	return false
}

// unwrapped is the command that actually runs once wrapper programs are skipped,
// or an inline command string a wrapper carries (`env -S`).
type unwrapped struct {
	index      int
	payload    string
	hasPayload bool
	unknown    bool
}

// unwrap follows wrapper programs (env, sudo, timeout, xargs, ...) to the command
// that runs. A wrapper form it cannot read comes back unknown: refused, not skipped.
func unwrap(words []string) unwrapped {
	i := 0
	for i < len(words) {
		switch path.Base(words[i]) {
		case "command":
			next, runs := skipCommand(words, i+1)
			if !runs {
				return unwrapped{index: -1}
			}
			i = next
		case "env":
			next, payload, hasPayload, unknown := skipEnv(words, i+1)
			if unknown {
				return unwrapped{unknown: true}
			}
			if hasPayload {
				return unwrapped{payload: payload, hasPayload: true}
			}
			i = next
		case "exec":
			next, ok := skipExec(words, i+1)
			if !ok {
				return unwrapped{unknown: true}
			}
			i = next
		case "nice":
			next, ok := skipNice(words, i+1)
			if !ok {
				return unwrapped{unknown: true}
			}
			i = next
		case "nohup":
			next, runs := skipNohup(words, i+1)
			if !runs {
				return unwrapped{index: -1}
			}
			i = next
		case "sudo", "doas":
			next, ok := skipSudo(words, i+1)
			if !ok {
				return unwrapped{unknown: true}
			}
			i = next
		case "timeout":
			next, ok := skipTimeout(words, i+1)
			if !ok {
				return unwrapped{unknown: true}
			}
			i = next
		case "xargs":
			next, ok := skipXargs(words, i+1)
			if !ok {
				return unwrapped{unknown: true}
			}
			i = next
		case "stdbuf":
			next, ok := skipStdoutBuffer(words, i+1)
			if !ok {
				return unwrapped{unknown: true}
			}
			i = next
		case "setsid":
			next, ok := skipSetsid(words, i+1)
			if !ok {
				return unwrapped{unknown: true}
			}
			i = next
		default:
			return unwrapped{index: i}
		}
	}
	return unwrapped{index: -1}
}

// skipCommand skips the `command` builtin's options. It reports false for a query
// (`command -v`), which runs nothing.
func skipCommand(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		if w == "-v" || w == "-V" {
			return j, false
		}
		if w == "--" {
			return j + 1, true
		}
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			j++
			continue
		}
		return j, true
	}
	return j, true
}

// envLongFlag lists env's long options that take no argument.
var envLongFlag = map[string]bool{
	"ignore-environment": true, "null": true, "block-signal": true, "default-signal": true,
	"ignore-signal": true, "list-signal-handling": true, "debug": true, "help": true,
	"version": true,
}

// skipEnv skips env's options and NAME=VALUE words. `env -S` carries a command
// string, returned as a payload; a computed one comes back unknown. An option the
// parser does not know comes back unknown rather than risk skipping the command.
func skipEnv(words []string, j int) (int, string, bool, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			return j + 1, "", false, false
		case w == "-S" || w == "--split-string":
			if j+1 >= len(words) {
				return len(words), "", false, false
			}
			return 0, words[j+1], true, words[j+1] == unknownWord
		case strings.HasPrefix(w, "--split-string="):
			payload := strings.TrimPrefix(w, "--split-string=")
			return 0, payload, true, payload == unknownWord
		case strings.HasPrefix(w, "-S") && len(w) > 2:
			payload := w[2:]
			return 0, payload, true, payload == unknownWord
		case w == "-u" || w == "-C" || w == "--unset" || w == "--chdir":
			j += 2
		case strings.HasPrefix(w, "--"):
			name, _, hasValue := strings.Cut(strings.TrimPrefix(w, "--"), "=")
			switch {
			case (name == "unset" || name == "chdir") && hasValue:
				j++
			case name == "unset" || name == "chdir":
				j += 2
			case envLongFlag[name]:
				j++
			default:
				return len(words), "", false, true
			}
		case strings.HasPrefix(w, "-") && len(w) > 1:
			j++
		case strings.Contains(w, "=") && !strings.HasPrefix(w, "="):
			j++
		default:
			return j, "", false, false
		}
	}
	return j, "", false, false
}

func skipExec(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			return j + 1, true
		case w == "-a":
			j += 2
		case strings.HasPrefix(w, "--"):
			return j, false
		case strings.HasPrefix(w, "-") && len(w) > 1:
			j++
		default:
			return j, true
		}
	}
	return j, true
}

func skipNice(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "-n" || w == "--adjustment":
			j += 2
		case w == "--help" || w == "--version":
			j++
		case strings.HasPrefix(w, "--"):
			return j, false
		case strings.HasPrefix(w, "-") && len(w) > 1:
			j++
		default:
			return j, true
		}
	}
	return j, true
}

// skipSetsid skips setsid's options: -c, -f, -w (and clusters of them), --ctty,
// --fork, --wait and --. An option it does not know comes back false.
func skipSetsid(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			return j + 1, true
		case w == "-c" || w == "-f" || w == "-w" || w == "--ctty" || w == "--fork" || w == "--wait":
			j++
		case strings.HasPrefix(w, "--"):
			return j, false
		case strings.HasPrefix(w, "-") && len(w) > 1:
			for k := 1; k < len(w); k++ {
				if w[k] != 'c' && w[k] != 'f' && w[k] != 'w' {
					return j, false
				}
			}
			j++
		default:
			return j, true
		}
	}
	return j, true
}

// skipNohup skips nohup's `--` and reports false for a query that runs nothing.
func skipNohup(words []string, j int) (int, bool) {
	for j < len(words) {
		switch words[j] {
		case "--":
			return j + 1, true
		case "--help", "--version":
			return j, false
		default:
			return j, true
		}
	}
	return j, true
}

// skipStdoutBuffer skips stdbuf's options (-i, -o, -e take a value).
func skipStdoutBuffer(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			return j + 1, true
		case w == "-i" || w == "-o" || w == "-e" || w == "--input" || w == "--output" || w == "--error":
			j += 2
		case strings.HasPrefix(w, "--input=") || strings.HasPrefix(w, "--output=") ||
			strings.HasPrefix(w, "--error="):
			j++
		case w == "--help" || w == "--version":
			j++
		case strings.HasPrefix(w, "--"):
			return j, false
		case strings.HasPrefix(w, "-") && len(w) > 1:
			j++
		default:
			return j, true
		}
	}
	return j, true
}

// sudoShortArgument lists the sudo short options that take an argument.
const sudoShortArgument = "ughpCDrtTUR"

// sudoLongArgument lists the sudo and doas long options that take an argument.
var sudoLongArgument = map[string]bool{
	"user": true, "group": true, "host": true, "prompt": true, "close-from": true,
	"chdir": true, "role": true, "type": true, "command-timeout": true,
	"other-user": true, "chroot": true,
}

// sudoLongFlag lists the sudo long options that take no argument.
var sudoLongFlag = map[string]bool{
	"askpass": true, "background": true, "bell": true, "preserve-env": true, "edit": true,
	"set-home": true, "login": true, "remove-timestamp": true, "reset-timestamp": true,
	"list": true, "non-interactive": true, "no-update": true, "preserve-groups": true,
	"stdin": true, "shell": true, "version": true, "validate": true, "help": true,
}

// skipSudo skips sudo's (and doas's) options. A short cluster's last letter decides
// whether the next word is its argument: `-u root` takes one, `-uroot` carries it.
// An option it does not know comes back false: refused rather than guessed.
func skipSudo(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		if w == "--" {
			return j + 1, true
		}
		if !strings.HasPrefix(w, "-") || w == "-" {
			return j, true
		}
		if strings.HasPrefix(w, "--") {
			name, _, hasValue := strings.Cut(strings.TrimPrefix(w, "--"), "=")
			switch {
			case sudoLongArgument[name]:
				if hasValue {
					j++
				} else {
					j += 2
				}
			case sudoLongFlag[name] || (name == "preserve-env" && hasValue):
				j++
			default:
				return j, false
			}
			continue
		}
		cluster := w[1:]
		takesNext := false
		for k := 0; k < len(cluster); k++ {
			if strings.IndexByte(sudoShortArgument, cluster[k]) >= 0 {
				takesNext = k == len(cluster)-1
				break
			}
		}
		if takesNext {
			j += 2
		} else {
			j++
		}
	}
	return j, true
}

// timeoutLongFlag lists timeout's long options that take no argument.
var timeoutLongFlag = map[string]bool{
	"preserve-status": true, "foreground": true, "verbose": true, "help": true, "version": true,
}

func skipTimeout(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			return j + 2, true
		case w == "-s" || w == "--signal" || w == "-k" || w == "--kill-after":
			j += 2
		case strings.HasPrefix(w, "--signal=") || strings.HasPrefix(w, "--kill-after="):
			j++
		case strings.HasPrefix(w, "--"):
			if !timeoutLongFlag[strings.TrimPrefix(w, "--")] {
				return j, false
			}
			j++
		case strings.HasPrefix(w, "-") && len(w) > 1:
			j++
		default:
			return j + 1, true
		}
	}
	return j + 1, true
}

// xargsShortArgument lists the xargs short options that take an argument.
var xargsShortArgument = map[string]bool{
	"I": true, "n": true, "P": true, "L": true, "s": true, "d": true, "E": true, "a": true,
}

// xargsLongArgument lists the xargs long options that take an argument.
var xargsLongArgument = map[string]bool{
	"arg-file": true, "delimiter": true, "eof": true, "max-args": true, "max-chars": true,
	"max-lines": true, "max-procs": true, "process-slot-var": true,
}

// xargsLongFlag lists the xargs long options that take no argument.
var xargsLongFlag = map[string]bool{
	"null": true, "no-run-if-empty": true, "interactive": true, "verbose": true,
	"exit": true, "open-tty": true, "show-limits": true, "help": true, "version": true,
	"replace": true,
}

func skipXargs(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			return j + 1, true
		case strings.HasPrefix(w, "--"):
			name, _, hasValue := strings.Cut(strings.TrimPrefix(w, "--"), "=")
			switch {
			case xargsLongArgument[name]:
				if hasValue {
					j++
				} else {
					j += 2
				}
			case xargsLongFlag[name] || strings.HasPrefix(name, "replace="):
				j++
			default:
				return j, false
			}
		case strings.HasPrefix(w, "-") && len(w) > 1:
			if len(w) == 2 && xargsShortArgument[w[1:]] {
				j += 2
			} else {
				j++
			}
		default:
			return j, true
		}
	}
	return j, true
}

// payloadState says whether a shell call carries an inline command string.
type payloadState int

const (
	noPayload payloadState = iota
	literalPayload
	unknownPayload
)

// shellPayload returns the command string of a `bash -c '…'` or `eval '…'` call.
func shellPayload(words []string) (string, payloadState) {
	if path.Base(words[0]) == "eval" {
		if len(words) < 2 {
			return "", noPayload
		}
		if slices.Contains(words[1:], unknownWord) {
			return "", unknownPayload
		}
		return strings.Join(words[1:], " "), literalPayload
	}
	if shellPrograms[path.Base(words[0])] {
		for i := 1; i+1 < len(words); i++ {
			w := words[i]
			if w == "--" {
				break
			}
			if hasCommandFlag(w) {
				if words[i+1] == unknownWord {
					return "", unknownPayload
				}
				return words[i+1], literalPayload
			}
		}
	}
	return "", noPayload
}

// hasCommandFlag reports a shell short-option cluster carrying `c` (`-c`, `-lc`,
// `-cl`, `-ce`): the next word is the command string.
func hasCommandFlag(word string) bool {
	if !strings.HasPrefix(word, "-") || strings.HasPrefix(word, "--") || len(word) < 2 {
		return false
	}
	return strings.IndexByte(word[1:], 'c') >= 0
}

// callWrites reads one simple command: the vault-cli call it runs, the shell
// string it runs, or a refusal when either is computed.
func callWrites(words []string, depth int) []FlagWrite {
	u := unwrap(words)
	if u.unknown {
		return []FlagWrite{{Unresolved: true}}
	}
	if u.hasPayload {
		if u.payload == unknownWord {
			return []FlagWrite{{Unresolved: true}}
		}
		return flagWrites(u.payload, depth+1)
	}
	if u.index < 0 || u.index >= len(words) {
		return nil
	}
	rest := words[u.index:]
	switch path.Base(rest[0]) {
	case vaultCLI:
		if write, ok := parseFlagWrite(rest); ok {
			return []FlagWrite{write}
		}
	case "eval":
		payload, state := shellPayload(rest)
		switch state {
		case unknownPayload:
			return []FlagWrite{{Unresolved: true}}
		case literalPayload:
			return flagWrites(payload, depth+1)
		}
	case "bash", "sh", "zsh", "dash", "ksh", "ash", "fish", "csh", "tcsh", "mksh":
		payload, state := shellPayload(rest)
		switch state {
		case unknownPayload:
			return []FlagWrite{{Unresolved: true}}
		case literalPayload:
			return flagWrites(payload, depth+1)
		}
	case unknownWord:
		return unknownProgramWrites(rest, depth)
	}
	return nil
}

// unknownProgramWrites covers a command whose program the shell computes. It may
// be vault-cli or a shell, so a flag write behind it is refused.
func unknownProgramWrites(words []string, depth int) []FlagWrite {
	if len(words) >= 2 && strings.HasPrefix(words[1], "-") &&
		!strings.HasPrefix(words[1], "--") && strings.HasSuffix(words[1], "c") {
		if len(words) < 3 || words[2] == unknownWord {
			return []FlagWrite{{Unresolved: true}}
		}
		return flagWrites(words[2], depth+1)
	}
	for i := 1; i+1 < len(words); i++ {
		kind, verb := words[i], words[i+1]
		kindMatch := kind == "task" || kind == "goal" || kind == "topic" || kind == unknownWord
		verbMatch := verb == "set" || verb == "clear" || verb == unknownWord
		if kindMatch && verbMatch {
			return []FlagWrite{{Unresolved: true}}
		}
	}
	return nil
}

// parseFlagWrite reads one vault-cli call.
func parseFlagWrite(words []string) (FlagWrite, bool) {
	var write FlagWrite
	var operands []string
	for i := 1; i < len(words); i++ {
		word := words[i]
		if word == "--" {
			operands = append(operands, words[i+1:]...)
			break
		}
		if !strings.HasPrefix(word, "--") {
			operands = append(operands, word)
			continue
		}
		name, value, inline := strings.Cut(word, "=")
		switch name {
		case "--vault", "--config", "--output", "--by", "--reason", "--gate-successor":
			if !inline && i+1 < len(words) {
				i++
				value = words[i]
			}
		}
		switch name {
		case "--vault", "--config":
			write.Unresolved = write.Unresolved || value == unknownWord
			write.Globals = append(write.Globals, name, value)
		case "--by":
			write.Unresolved = write.Unresolved || value == unknownWord
			write.By = value
		}
	}
	return classifyFlagWrite(write, operands)
}

// classifyFlagWrite reads the operands: kind, verb, page, field and value.
func classifyFlagWrite(write FlagWrite, operands []string) (FlagWrite, bool) {
	operand := func(i int) string {
		if i < len(operands) {
			return operands[i]
		}
		return ""
	}
	kind, verb, field := operand(0), operand(1), operand(3)
	write.Kind, write.Page = kind, operand(2)
	switch kind {
	case "task", "goal", "topic", unknownWord:
	default:
		return FlagWrite{}, false
	}
	switch verb {
	case "set", "clear":
	case unknownWord:
		// `task "$@"` in a wrapper function hides the verb and all that follows.
		write.Unresolved = true
		return write, true
	default:
		return FlagWrite{}, false
	}
	if kind == unknownWord || write.Page == unknownWord || field == unknownWord {
		if isLiteralField(field) && !isFlagField(field) {
			return FlagWrite{}, false
		}
		write.Unresolved = true
		return write, true
	}
	if !isFlagField(field) {
		return FlagWrite{}, false
	}
	if verb == "set" {
		value := operand(4)
		write.Unresolved = write.Unresolved || value == unknownWord
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "yes":
			write.AsOperator = isOperatorActor(write.By)
		}
	}
	return write, true
}

// isFlagField reports a field that holds the flag or its provenance.
func isFlagField(field string) bool {
	switch field {
	case "flag", "flag_set_by", "flag_set_at":
		return true
	}
	return false
}

// isLiteralField reports a field the command names in full.
func isLiteralField(field string) bool {
	return field != "" && field != unknownWord
}
