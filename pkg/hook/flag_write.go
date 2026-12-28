// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook

import (
	"path"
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
			i = skipExec(words, i+1)
		case "nice":
			i = skipNice(words, i+1)
		case "nohup":
			i++
		case "sudo":
			i = skipSudo(words, i+1)
		case "timeout":
			i = skipTimeout(words, i+1)
		case "xargs":
			i = skipXargs(words, i+1)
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

// skipEnv skips env's options and NAME=VALUE words. `env -S` carries a command
// string, returned as a payload; a computed one comes back unknown.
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

func skipExec(words []string, j int) int {
	for j < len(words) {
		w := words[j]
		if w == "--" {
			return j + 1
		}
		if w == "-a" {
			j += 2
			continue
		}
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			j++
			continue
		}
		return j
	}
	return j
}

func skipNice(words []string, j int) int {
	for j < len(words) {
		w := words[j]
		if w == "-n" || w == "--adjustment" {
			j += 2
			continue
		}
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			j++
			continue
		}
		return j
	}
	return j
}

// sudoShortArgument lists the sudo short options that take an argument.
const sudoShortArgument = "ughpCDrtTUR"

// sudoLongArgument lists the sudo long options that take an argument.
var sudoLongArgument = map[string]bool{
	"user": true, "group": true, "host": true, "prompt": true, "close-from": true,
	"chdir": true, "role": true, "type": true, "command-timeout": true,
	"other-user": true, "chroot": true,
}

func skipSudo(words []string, j int) int {
	for j < len(words) {
		w := words[j]
		if w == "--" {
			return j + 1
		}
		if !strings.HasPrefix(w, "-") || w == "-" {
			return j
		}
		if strings.HasPrefix(w, "--") {
			if !strings.Contains(w, "=") && sudoLongArgument[strings.TrimPrefix(w, "--")] {
				j++
			}
			j++
			continue
		}
		cluster := w[1:]
		if len(cluster) == 1 && strings.ContainsRune(sudoShortArgument, rune(cluster[0])) {
			j++
		}
		j++
	}
	return j
}

func skipTimeout(words []string, j int) int {
	for j < len(words) {
		w := words[j]
		if w == "--" {
			return j + 2
		}
		if w == "-s" || w == "--signal" || w == "-k" || w == "--kill-after" {
			j += 2
			continue
		}
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			j++
			continue
		}
		break
	}
	return j + 1
}

// xargsArgument lists the xargs options that take an argument.
var xargsArgument = map[string]bool{
	"-I": true, "-n": true, "-P": true, "-L": true, "-s": true, "-d": true, "-E": true,
	"-a": true,
}

func skipXargs(words []string, j int) int {
	for j < len(words) {
		w := words[j]
		if w == "--" {
			return j + 1
		}
		if !strings.HasPrefix(w, "-") || w == "-" {
			return j
		}
		if xargsArgument[w] {
			j++
		}
		j++
	}
	return j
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
	switch path.Base(words[0]) {
	case "eval":
		if len(words) < 2 {
			return "", noPayload
		}
		if slices.Contains(words[1:], unknownWord) {
			return "", unknownPayload
		}
		return strings.Join(words[1:], " "), literalPayload
	case "bash", "sh", "zsh":
		for i := 1; i+1 < len(words); i++ {
			w := words[i]
			if w == "--" {
				break
			}
			if strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") &&
				strings.HasSuffix(w, "c") {
				if words[i+1] == unknownWord {
					return "", unknownPayload
				}
				return words[i+1], literalPayload
			}
		}
	}
	return "", noPayload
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
	case "bash", "sh", "zsh", "eval":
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
	i := 1
	for i+1 < len(words) && strings.HasPrefix(words[i], "-") {
		if words[i] == "--" {
			i++
			break
		}
		i += 2
	}
	if i+1 < len(words) {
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
