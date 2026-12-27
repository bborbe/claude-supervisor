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
	// Program is the vault-cli binary as the command names it.
	Program string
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
	// Unresolved marks a call that may write a flag but whose page, field or value
	// is computed by the shell.
	Unresolved bool
}

// unknownWord stands for a shell word whose value is not written in the command.
const unknownWord = "\x00"

// flagWriteMaxDepth bounds how deep `bash -c` payloads are followed.
const flagWriteMaxDepth = 3

// FlagWrites returns the calls in command that change a page's flag. It decides on
// the parsed tree, so a command that only mentions such a call returns none. A
// command the shell cannot parse never runs and returns none.
func FlagWrites(command string) []FlagWrite {
	return flagWrites(command, 0)
}

func flagWrites(command string, depth int) []FlagWrite {
	if depth > flagWriteMaxDepth {
		return nil
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).
		Parse(strings.NewReader(command), "")
	if err != nil {
		return nil
	}
	values := literalVariables(file)
	mentionsFlag := false
	var calls [][]string
	syntax.Walk(file, func(node syntax.Node) bool {
		call, ok := node.(*syntax.CallExpr)
		if !ok || call == nil || len(call.Args) == 0 {
			return true
		}
		words := make([]string, 0, len(call.Args))
		for _, arg := range call.Args {
			words = append(words, wordValue(arg, values))
		}
		mentionsFlag = mentionsFlag || slices.ContainsFunc(words, isFlagField)
		calls = append(calls, words)
		return true
	})
	var writes []FlagWrite
	for _, words := range calls {
		if payload, ok := shellPayload(words); ok {
			writes = append(writes, flagWrites(payload, depth+1)...)
			continue
		}
		if start := vaultCLIIndex(words); start >= 0 {
			if write, ok := parseFlagWrite(words[start:], mentionsFlag); ok {
				writes = append(writes, write)
			}
		}
	}
	return writes
}

// literalVariables returns the variables that have exactly one, literal value.
func literalVariables(file *syntax.File) map[string]string {
	values := map[string]string{}
	syntax.Walk(file, func(node syntax.Node) bool {
		switch typed := node.(type) {
		case *syntax.Assign:
			if typed == nil || typed.Name == nil {
				return true
			}
			value := unknownWord
			if typed.Value != nil && !typed.Append {
				value = wordValue(typed.Value, nil)
			}
			if known, seen := values[typed.Name.Value]; seen && known != value {
				value = unknownWord
			}
			values[typed.Name.Value] = value
		case *syntax.WordIter:
			if typed != nil && typed.Name != nil {
				values[typed.Name.Value] = unknownWord
			}
		}
		return true
	})
	return values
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

// shellPayload returns the script of a `bash -c '…'` or `eval '…'` call.
func shellPayload(words []string) (string, bool) {
	switch path.Base(words[0]) {
	case "eval":
		if slices.Contains(words, unknownWord) {
			return "", false
		}
		return strings.Join(words[1:], " "), true
	case "bash", "sh", "zsh":
		for i := 1; i+1 < len(words); i++ {
			if strings.HasPrefix(words[i], "-") && !strings.HasPrefix(words[i], "--") &&
				strings.HasSuffix(words[i], "c") {
				return words[i+1], words[i+1] != unknownWord
			}
		}
	}
	return "", false
}

// vaultCLIIndex returns where the vault-cli call starts in words, or -1. A program
// that runs another one may stand before it; any other program only mentions it.
func vaultCLIIndex(words []string) int {
	isVaultCLI := func(word string) bool { return path.Base(word) == "vault-cli" }
	if isVaultCLI(words[0]) {
		return 0
	}
	switch path.Base(words[0]) {
	case "command", "env", "exec", "nice", "nohup", "sudo", "timeout", "xargs":
		return slices.IndexFunc(words, isVaultCLI)
	}
	return -1
}

// parseFlagWrite reads one vault-cli call. mentionsFlag says that a flag field is
// written somewhere in the command, which is what makes a call with computed
// arguments suspicious.
func parseFlagWrite(words []string, mentionsFlag bool) (FlagWrite, bool) {
	write := FlagWrite{Program: words[0]}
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
	return classifyFlagWrite(write, operands, mentionsFlag)
}

// classifyFlagWrite reads the operands: kind, verb, page, field and value.
func classifyFlagWrite(write FlagWrite, operands []string, mentionsFlag bool) (FlagWrite, bool) {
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
		return write, mentionsFlag
	default:
		return FlagWrite{}, false
	}
	hidden := kind == unknownWord || write.Page == unknownWord || field == unknownWord
	if hidden {
		write.Unresolved = true
		return write, isFlagField(field) || (!isLiteralField(field) && mentionsFlag)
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
