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
	// DirectProvenance marks a write straight to flag_set_by or flag_set_at.
	DirectProvenance bool
}

// vaultCLI is the program whose calls are read.
const vaultCLI = "vault-cli"

// unknownWord stands for a shell word whose value is not written in the command
// and which the shell can expand into several words (an unquoted expansion,
// command substitution, glob or brace expansion).
const unknownWord = "\x00"

// quotedUnknownWord stands for a shell word whose value is not written in the
// command but which is quoted: it cannot split, so the operands after it stay
// where they are.
const quotedUnknownWord = "\x01"

// pureUnknownWord stands for a quoted word that is nothing but an expansion:
// its whole value is computed, with no literal text around it.
const pureUnknownWord = "\x02"

// isUnknownWord reports a word whose value the command does not write out.
func isUnknownWord(word string) bool {
	return word == unknownWord || word == quotedUnknownWord || word == pureUnknownWord
}

// containsUnknown reports an unknown word in words.
func containsUnknown(words []string) bool {
	for _, w := range words {
		if isUnknownWord(w) {
			return true
		}
	}
	return false
}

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
	// A prefix assignment (`X=flag cmd`) and a function definition are told apart
	// from a plain assignment by a first pass over the tree.
	prefixAssigns := map[*syntax.Assign]bool{}
	funcNames := map[string]bool{}
	syntax.Walk(file, func(node syntax.Node) bool {
		switch typed := node.(type) {
		case *syntax.CallExpr:
			if typed != nil && len(typed.Args) > 0 {
				// A standalone assignment is a CallExpr with no Args; an assignment
				// in front of a command applies to that command only.
				for _, assign := range typed.Assigns {
					if assign != nil {
						prefixAssigns[assign] = true
					}
				}
			}
		case *syntax.FuncDecl:
			if typed != nil && typed.Name != nil {
				funcNames[typed.Name.Value] = true
			}
		}
		return true
	})
	values := map[string]string{}
	poisonAll := func() {
		for name := range values {
			values[name] = unknownWord
		}
	}
	type walkFrame struct {
		saved  map[string]string
		scoped bool
	}
	var stack []walkFrame
	scopedDepth := 0
	var writes []FlagWrite
	cdSeen := false
	syntax.Walk(file, func(node syntax.Node) bool {
		if node == nil {
			if n := len(stack); n > 0 {
				frame := stack[n-1]
				stack = stack[:n-1]
				if frame.scoped {
					scopedDepth--
				}
				if frame.saved != nil {
					values = frame.saved
				}
			}
			return true
		}
		frame := walkFrame{}
		switch node.(type) {
		case *syntax.FuncDecl:
			// A function body runs later, under values the definition site does not
			// know: every variable it does not set itself is unknown.
			frame.saved = values
			values = map[string]string{}
		case *syntax.Subshell, *syntax.CmdSubst, *syntax.ProcSubst,
			*syntax.IfClause, *syntax.ForClause, *syntax.WhileClause,
			*syntax.CaseClause, *syntax.BinaryCmd, *syntax.ArithmCmd, *syntax.ArithmExp:
			// An assignment here runs in a subshell, or only on one branch or
			// iteration: it does not set the variable for certain.
			frame.scoped = true
			scopedDepth++
		}
		stack = append(stack, frame)
		switch typed := node.(type) {
		case *syntax.Assign:
			if typed == nil || typed.Name == nil {
				return true
			}
			name := typed.Name.Value
			if typed.Index != nil || prefixAssigns[typed] || scopedDepth > 0 {
				// A prefix or indexed assignment, or one inside a subshell, branch,
				// loop or command substitution: the variable is no longer known.
				values[name] = unknownWord
				return true
			}
			value := unknownWord
			if typed.Value != nil && !typed.Append {
				value = wordValue(typed.Value, values)
			}
			if known, seen := values[name]; seen && known != value {
				value = unknownWord
			}
			values[name] = value
		case *syntax.DeclClause:
			// `declare -n X=Y` (also local/typeset/nameref) makes X a nameref: a later
			// assignment to X writes Y, so the parser cannot know what X holds.
			if typed == nil || typed.Variant == nil {
				return true
			}
			nameref := typed.Variant.Value == "nameref"
			if !nameref {
				switch typed.Variant.Value {
				case "declare", "typeset", "local":
					for _, arg := range typed.Args {
						if arg != nil && arg.Value != nil &&
							shortFlagWord(wordValue(arg.Value, values), 'n') {
							nameref = true
							break
						}
					}
				}
			}
			if nameref {
				poisonAll()
				for _, arg := range typed.Args {
					if arg != nil && arg.Name != nil {
						values[arg.Name.Value] = unknownWord
					}
				}
			}
		case *syntax.BinaryArithm:
			// `((X=flag))`, `((X+=flag))` and the like assign X.
			if typed == nil || typed.X == nil {
				return true
			}
			switch typed.Op {
			case syntax.Assgn, syntax.AddAssgn, syntax.SubAssgn, syntax.MulAssgn,
				syntax.QuoAssgn, syntax.RemAssgn, syntax.AndAssgn, syntax.OrAssgn,
				syntax.XorAssgn, syntax.ShlAssgn, syntax.ShrAssgn, syntax.AndBoolAssgn,
				syntax.OrBoolAssgn, syntax.XorBoolAssgn:
				if word, ok := typed.X.(*syntax.Word); ok {
					if name := wordValue(word, values); name != "" && name != unknownWord {
						values[name] = unknownWord
					}
				}
			}
		case *syntax.UnaryArithm:
			// `((X++))` and `((--X))` assign X.
			if typed == nil || typed.X == nil {
				return true
			}
			if typed.Op == syntax.Inc || typed.Op == syntax.Dec {
				if word, ok := typed.X.(*syntax.Word); ok {
					if name := wordValue(word, values); name != "" && name != unknownWord {
						values[name] = unknownWord
					}
				}
			}
		case *syntax.WordIter:
			if typed != nil && typed.Name != nil {
				values[typed.Name.Value] = unknownWord
			}
		case *syntax.Stmt:
			if typed != nil && stmtShellReadsStdin(typed, values, false, false) {
				writes = append(writes, FlagWrite{Unresolved: true})
			}
		case *syntax.BinaryCmd:
			if typed != nil && (typed.Op == syntax.Pipe || typed.Op == syntax.PipeAll) &&
				stmtShellReadsStdin(typed.Y, values, true, stmtMentionsWrite(typed.X, values)) {
				writes = append(writes, FlagWrite{Unresolved: true})
			}
		case *syntax.CallExpr:
			if typed == nil || len(typed.Args) == 0 {
				return true
			}
			words := callWords(typed, values)
			if hasProcSubstShell(words, typed) {
				writes = append(writes, FlagWrite{Unresolved: true})
			}
			if isAliasCall(words) && slices.ContainsFunc(
				words[1:], func(w string) bool {
					return strings.Contains(w, vaultCLI) || strings.Contains(w, "flag") ||
						isUnknownWord(w)
				},
			) {
				writes = append(writes, FlagWrite{Unresolved: true})
			}
			if callChangesDir(words) {
				// The hook reads the page from its own cwd; after a `cd` a write
				// without --vault would target another vault.
				cdSeen = true
			}
			callW := callWrites(words, depth)
			if cdSeen {
				for i := range callW {
					if !slices.Contains(callW[i].Globals, "--vault") {
						callW[i].Unresolved = true
					}
				}
			}
			writes = append(writes, callW...)
			if len(words) > 0 && funcNames[words[0]] {
				// A shell function can change any variable.
				poisonAll()
			}
			if callPoisonsVariables(words) {
				poisonAll()
			}
		}
		return true
	})
	return writes
}

// callPoisonsVariables reports a builtin that can set a variable to a value the
// parser cannot see: unset, read, eval and source (or `.`), mapfile and readarray,
// getopts, `printf -v`, and a nameref declared with `declare -n`, `typeset -n` or
// `local -n` (a later assignment writes through the reference).
func callPoisonsVariables(words []string) bool {
	u := unwrap(words)
	if u.hasPayload || u.unknown || u.index < 0 || u.index >= len(words) {
		return false
	}
	rest := words[u.index+1:]
	switch path.Base(words[u.index]) {
	case "unset", "read", "eval", "source", ".", "mapfile", "readarray", "getopts", "let":
		return true
	case "printf":
		return shortFlagBeforeSeparator(rest, 'v')
	case "declare", "typeset", "local":
		return shortFlagBeforeSeparator(rest, 'n')
	}
	return false
}

// shortFlagBeforeSeparator reports a word before a `--` that carries a short
// option letter, alone or in a cluster (`-v`, `-an`).
func shortFlagBeforeSeparator(words []string, letter byte) bool {
	for _, w := range words {
		if w == "--" {
			return false
		}
		if shortFlagWord(w, letter) {
			return true
		}
	}
	return false
}

// shortFlagWord reports a word that is a short option carrying letter, alone or
// in a cluster (`-n`, `-rn`).
func shortFlagWord(word string, letter byte) bool {
	return len(word) > 1 && word[0] == '-' && !strings.HasPrefix(word, "--") &&
		strings.IndexByte(word[1:], letter) >= 0
}

// callWords returns the words a call's arguments become after the shell expands
// them. An unquoted parameter expansion is split on whitespace: `$CMD` holding
// "task clear A flag" is four words, not one.
func callWords(call *syntax.CallExpr, values map[string]string) []string {
	words := make([]string, 0, len(call.Args))
	for _, arg := range call.Args {
		words = append(words, argWords(arg, values)...)
	}
	return words
}

// argWords returns the words one argument becomes. Only the text of unquoted
// parameter expansions is split on whitespace, the way the shell splits it; quoted
// spans and literals stay in their word.
func argWords(word *syntax.Word, values map[string]string) []string {
	if word == nil {
		return []string{unknownWord}
	}
	if !hasUnquotedExpansion(word.Parts, false) {
		value := partsValue(word.Parts, values, false)
		if value == unknownWord {
			if wordSplits(word.Parts) {
				return []string{unknownWord}
			}
			if pureExpansion(word.Parts) {
				// The whole word is computed, with no literal text around it.
				return []string{pureUnknownWord}
			}
			// A quoted expansion cannot split into several words: the word is
			// unknown, but the operands after it stay where they are.
			return []string{quotedUnknownWord}
		}
		return []string{value}
	}
	fields := partsFields(word.Parts, values)
	for i, field := range fields {
		if !isUnknownWord(field) && (hasBraceExpansion(field) || hasGlob(field)) {
			// The shell globs or brace-expands the expanded text too.
			fields[i] = unknownWord
		}
	}
	return fields
}

// pureExpansion reports a word that is only expansions, with no literal text:
// its entire value is computed.
func pureExpansion(parts []syntax.WordPart) bool {
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		switch typed := part.(type) {
		case *syntax.Lit:
			if unescape(typed.Value, false) != "" {
				return false
			}
		case *syntax.SglQuoted:
			if typed.Value != "" {
				return false
			}
		case *syntax.DblQuoted:
			if !pureExpansion(typed.Parts) {
				return false
			}
		case *syntax.ParamExp, *syntax.CmdSubst, *syntax.ArithmExp:
		default:
			return false
		}
	}
	return true
}

// wordSplits reports a word the shell can expand into several words or match
// several files: an unquoted expansion, command substitution, arithmetic
// expansion or process substitution, or an unquoted glob or brace expansion.
func wordSplits(parts []syntax.WordPart) bool {
	for _, part := range parts {
		switch typed := part.(type) {
		case *syntax.Lit:
			if hasBraceExpansion(typed.Value) || hasGlob(typed.Value) {
				return true
			}
		case *syntax.DblQuoted, *syntax.SglQuoted:
			// a quoted span never splits
		default:
			// any other unquoted part: assume it can split
			_ = typed
			return true
		}
	}
	return false
}

// partsFields splits a word the way the shell does: an unquoted parameter
// expansion's value is split on whitespace; a quoted span or literal is not. An
// unknown expansion makes its whole field unknown, including a literal prefix
// (`fla$X` could be `flag`).
func partsFields(parts []syntax.WordPart, values map[string]string) []string {
	var fields []string
	var cur strings.Builder
	hasCur := false
	curUnknown := false
	flush := func() {
		if hasCur {
			if curUnknown {
				fields = append(fields, unknownWord)
			} else {
				fields = append(fields, cur.String())
			}
			cur.Reset()
			hasCur = false
			curUnknown = false
		}
	}
	for _, part := range parts {
		expansion, isExpansion := part.(*syntax.ParamExp)
		if !isExpansion {
			text := partsValue([]syntax.WordPart{part}, values, false)
			if text == unknownWord {
				curUnknown = true
				hasCur = true
				continue
			}
			cur.WriteString(text)
			hasCur = true
			continue
		}
		value, known := values[plainParameter(expansion)]
		if !known || value == unknownWord {
			curUnknown = true
			hasCur = true
			continue
		}
		leading := len(value) > 0 && isShellSpace(value[0])
		trailing := len(value) > 0 && isShellSpace(value[len(value)-1])
		pieces := strings.Fields(value)
		if len(pieces) == 0 {
			// An empty expansion contributes nothing: `fl${X}ag` with X empty is
			// the one word `flag`. Only whitespace splits the word.
			if leading || trailing {
				flush()
			}
			continue
		}
		if leading {
			flush()
		}
		cur.WriteString(pieces[0])
		hasCur = true
		for _, piece := range pieces[1:] {
			flush()
			cur.WriteString(piece)
			hasCur = true
		}
		if trailing {
			flush()
		}
	}
	flush()
	return fields
}

func isShellSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

// hasUnquotedExpansion reports an unquoted parameter expansion in parts, which the
// shell word-splits.
func hasUnquotedExpansion(parts []syntax.WordPart, quoted bool) bool {
	if quoted {
		return false
	}
	for _, part := range parts {
		if _, ok := part.(*syntax.ParamExp); ok {
			return true
		}
	}
	return false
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
			if !quoted && (hasBraceExpansion(typed.Value) || hasGlob(typed.Value)) {
				// Brace expansion (`{flag,flag}`, `{a..b}`) and pathname globs (`fla?`,
				// `*`) are done by the shell, not the parser: an unquoted word that
				// expands could stand for anything. `{}` and `{name}` stay literal.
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

// hasGlob reports an unquoted pathname glob: `*`, `?`, or a bracket expression
// `[a-z]`. A lone `[` (the test command) is not a glob.
func hasGlob(text string) bool {
	if strings.ContainsAny(text, "*?") {
		return true
	}
	i := strings.IndexByte(text, '[')
	return i >= 0 && strings.IndexByte(text[i+1:], ']') >= 0
}

// hasBraceExpansion reports an unquoted brace expansion: `{a,b}` or `{a..b}`.
func hasBraceExpansion(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] != '{' {
			continue
		}
		depth := 0
		for j := i; j < len(text); j++ {
			switch text[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					inner := text[i+1 : j]
					if strings.Contains(inner, ",") || strings.Contains(inner, "..") {
						return true
					}
					i = j
					j = len(text)
				}
			}
		}
	}
	return false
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

// flagFieldWord matches the flag fields as words, not the tail of another word.
var flagFieldWord = regexp.MustCompile(`(^|[^A-Za-z0-9_-])flag(_set_by|_set_at)?([^A-Za-z0-9_-]|$)`)

// dequotedMentionsFlagWrite reports a command the parser could not read that still
// names vault-cli or a flag field once quotes and backslashes are dropped. The
// program name may be computed (`$CLI task clear A flag &|`), so the field word
// counts on its own.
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
	return vaultCLIWord.MatchString(text) || flagFieldWord.MatchString(text)
}

// stmtShellReadsStdin reports a statement whose command is a shell (or a computed
// program that could be one) reading its script from stdin: a pipe on its left,
// or a heredoc or redirection on the statement. A `-c` string or a script operand
// means stdin is only data.
func stmtShellReadsStdin(
	stmt *syntax.Stmt, values map[string]string, fedByPipe, sourceMentionsWrite bool,
) bool {
	if stmt == nil {
		return false
	}
	if call, ok := stmt.Cmd.(*syntax.CallExpr); ok {
		return callShellReadsStdin(call, values, fedByPipe, sourceMentionsWrite, hasInputRedir(stmt))
	}
	if stmt.Cmd == nil {
		// A redirection on its own runs nothing.
		return false
	}
	// A compound command (`{ bash; } <<EOF`, `( sh ) | …`) carries the redirection
	// itself: any shell inside it reads the script from stdin.
	if !fedByPipe && !hasInputRedir(stmt) {
		return false
	}
	found := false
	syntax.Walk(stmt.Cmd, func(node syntax.Node) bool {
		if found {
			return false
		}
		if call, ok := node.(*syntax.CallExpr); ok && call != nil && len(call.Args) > 0 {
			if callShellReadsStdin(call, values, false, false, true) {
				found = true
			}
		}
		return !found
	})
	return found
}

func hasInputRedir(stmt *syntax.Stmt) bool {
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

func callShellReadsStdin(
	call *syntax.CallExpr, values map[string]string, fedByPipe, sourceMentionsWrite, stdinFed bool,
) bool {
	if call == nil || len(call.Args) == 0 {
		return false
	}
	if !fedByPipe && !stdinFed {
		return false
	}
	return wordsReadStdin(callWords(call, values), 0, fedByPipe, sourceMentionsWrite)
}

// wordsReadStdin reports a command that reads its script from stdin: a shell with
// no -c string and no script operand (or with -s), also reached through a wrapper
// or a command string (`sudo -s`, `env -S`, `eval`).
func wordsReadStdin(words []string, depth int, fedByPipe, sourceMentionsWrite bool) bool {
	if depth > flagWriteMaxDepth {
		return true
	}
	u := unwrap(words)
	if u.unknown {
		return true
	}
	if u.hasPayload {
		if isUnknownWord(u.payload) {
			return true
		}
		return commandStringReadsStdin(u.payload, depth+1, fedByPipe, sourceMentionsWrite)
	}
	if u.index < 0 || u.index >= len(words) {
		// e.g. `sudo -s` with no command: a shell reading stdin.
		return true
	}
	base := path.Base(words[u.index])
	programUnknown := isUnknownWord(words[u.index])
	if programUnknown {
		if _, _, _, hasS := parseShellOptions(words[u.index+1:], false); hasS {
			// `-s` names stdin as the script, whatever the pipe carried.
			return true
		}
	}
	if base == "eval" {
		if len(words) < 2 {
			return false
		}
		if containsUnknown(words[1:]) {
			return true
		}
		return commandStringReadsStdin(
			strings.Join(words[1:], " "), depth+1, fedByPipe, sourceMentionsWrite,
		)
	}
	if !shellPrograms[base] {
		if !programUnknown {
			return false
		}
		if !fedByPipe {
			return true
		}
		for _, w := range words[u.index+1:] {
			if strings.HasPrefix(w, "-") {
				// A computed program fed by a pipe with options looks like a shell
				// reading the pipe as its script.
				return true
			}
		}
		return sourceMentionsWrite
	}
	_, state, hasOperand, hasS := parseShellOptions(words[u.index+1:], base == "fish")
	switch state {
	case unknownPayload:
		return true
	case literalPayload:
		// A `-c` string can itself start a shell that reads the same stdin.
		payload, _ := shellPayload(words[u.index:])
		return commandStringReadsStdin(payload, depth+1, fedByPipe, sourceMentionsWrite)
	}
	if hasOperand && !hasS {
		return false // a script file operand
	}
	if fedByPipe && programUnknown {
		return sourceMentionsWrite
	}
	return true
}

// commandStringReadsStdin reports a command string that runs a shell reading stdin.
func commandStringReadsStdin(command string, depth int, fedByPipe, sourceMentionsWrite bool) bool {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).
		Parse(strings.NewReader(command), "")
	if err != nil {
		return dequotedMentionsFlagWrite(command)
	}
	found := false
	syntax.Walk(file, func(node syntax.Node) bool {
		if found {
			return false
		}
		if call, ok := node.(*syntax.CallExpr); ok && call != nil && len(call.Args) > 0 {
			if wordsReadStdin(callWords(call, nil), depth, fedByPipe, sourceMentionsWrite) {
				found = true
			}
		}
		return !found
	})
	return found
}

// stmtMentionsWrite reports whether a statement names vault-cli or a flag in its
// own words, so a pipe from it could carry a flag write into a shell.
func stmtMentionsWrite(stmt *syntax.Stmt, values map[string]string) bool {
	if stmt == nil {
		return false
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.CallExpr:
		return wordsMentionWrite(callWords(cmd, values))
	case *syntax.BinaryCmd:
		return stmtMentionsWrite(cmd.X, values) || stmtMentionsWrite(cmd.Y, values)
	}
	if stmt.Cmd == nil {
		return false
	}
	found := false
	syntax.Walk(stmt.Cmd, func(node syntax.Node) bool {
		if found {
			return false
		}
		if call, ok := node.(*syntax.CallExpr); ok && call != nil && len(call.Args) > 0 {
			if wordsMentionWrite(callWords(call, values)) {
				found = true
			}
		}
		return !found
	})
	return found
}

// wordsMentionWrite reports whether any word names vault-cli or a flag, or is
// unknown and so could stand for anything.
func wordsMentionWrite(words []string) bool {
	for _, word := range words {
		if isUnknownWord(word) || strings.Contains(word, vaultCLI) || strings.Contains(word, "flag") {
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
	viaXargs   bool
}

// unwrap follows wrapper programs (env, sudo, timeout, xargs, ...) to the command
// that runs. A wrapper form it cannot read comes back unknown: refused, not skipped.
func unwrap(words []string) unwrapped {
	i := 0
	viaXargs := false
	for i < len(words) {
		switch path.Base(words[i]) {
		case "command":
			next, runs := skipCommand(words, i+1)
			if !runs {
				return unwrapped{index: -1}
			}
			i = next
		case "builtin":
			// `builtin` runs the builtin it names: the same call, not a wrapper.
			if i+1 >= len(words) {
				return unwrapped{index: -1}
			}
			i++
		case "env":
			next, payload, hasPayload, unknown, trailing := skipEnv(words, i+1)
			if unknown || (hasPayload && (trailing || payload == "-")) {
				return unwrapped{unknown: true}
			}
			if hasPayload {
				return unwrapped{payload: payload, hasPayload: true, viaXargs: viaXargs}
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
			next, ok, shellString := skipSudo(words, i+1)
			if !ok {
				return unwrapped{unknown: true}
			}
			if shellString {
				if next >= len(words) {
					return unwrapped{index: -1}
				}
				if containsUnknown(words[next:]) {
					return unwrapped{unknown: true}
				}
				return unwrapped{
					payload:    strings.Join(words[next:], " "),
					hasPayload: true,
					viaXargs:   viaXargs,
				}
			}
			i = next
		case "time":
			next, ok := skipTime(words, i+1)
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
			viaXargs = true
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
			return unwrapped{index: i, viaXargs: viaXargs}
		}
	}
	return unwrapped{index: -1, viaXargs: viaXargs}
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
func skipEnv(words []string, j int) (int, string, bool, bool, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			j++
			for j < len(words) && strings.Contains(words[j], "=") &&
				!strings.HasPrefix(words[j], "=") {
				j++
			}
			return j, "", false, false, false
		case w == "-":
			// A bare `-` is env's short form of -i.
			j++
		case w == "-S" || w == "--split-string":
			if j+1 >= len(words) {
				return len(words), "", false, false, false
			}
			return 0, words[j+1], true, isUnknownWord(words[j+1]), j+2 < len(words)
		case strings.HasPrefix(w, "--split-string="):
			payload := strings.TrimPrefix(w, "--split-string=")
			return 0, payload, true, isUnknownWord(payload), j+1 < len(words)
		case strings.HasPrefix(w, "-S") && len(w) > 2:
			payload := w[2:]
			return 0, payload, true, isUnknownWord(payload), j+1 < len(words)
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
				return len(words), "", false, true, false
			}
		case strings.HasPrefix(w, "-") && len(w) > 1:
			cluster := w[1:]
			for k := 0; k < len(cluster); k++ {
				switch cluster[k] {
				case 'i', '0', 'v':
				case 'S':
					payload := cluster[k+1:]
					if payload == "" {
						if j+1 >= len(words) {
							return len(words), "", false, false, false
						}
						return 0, words[j+1], true, isUnknownWord(words[j+1]), j+2 < len(words)
					}
					return 0, payload, true, isUnknownWord(payload), j+1 < len(words)
				case 'u', 'C':
					if k == len(cluster)-1 {
						j++ // its argument is the next word
					}
					k = len(cluster) // the rest of the cluster is the argument
				default:
					return len(words), "", false, true, false
				}
			}
			j++
		case strings.Contains(w, "=") && !strings.HasPrefix(w, "="):
			j++
		default:
			return j, "", false, false, false
		}
	}
	return j, "", false, false, false
}

func skipExec(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			return j + 1, true
		case strings.HasPrefix(w, "--"):
			return j, false
		case strings.HasPrefix(w, "-") && len(w) > 1:
			cluster := w[1:]
			takesNext := false
			for k := 0; k < len(cluster); k++ {
				switch cluster[k] {
				case 'a':
					if k == len(cluster)-1 {
						takesNext = true
					}
					k = len(cluster)
				case 'c', 'l':
				default:
					return j, false
				}
			}
			if takesNext {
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

// sudoKnownShort lists every sudo short option letter; any other is refused.
const sudoKnownShort = "ABbEeHhiKklNnPpSsVvughpCDrtTUR"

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
func skipSudo(words []string, j int) (int, bool, bool) {
	shellString := false
	for j < len(words) {
		w := words[j]
		if w == "--" {
			return j + 1, true, shellString
		}
		if !strings.HasPrefix(w, "-") || w == "-" {
			return j, true, shellString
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
			case name == "shell" || name == "login":
				// The remaining words are passed to a shell as its command string.
				shellString = true
				j++
			case sudoLongFlag[name] || (name == "preserve-env" && hasValue):
				j++
			default:
				return j, false, false
			}
			continue
		}
		cluster := w[1:]
		takesNext := false
		for k := 0; k < len(cluster); k++ {
			if strings.IndexByte(sudoKnownShort, cluster[k]) < 0 {
				return j, false, false
			}
			if strings.ContainsRune("si", rune(cluster[k])) {
				shellString = true
			}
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
	return j, true, shellString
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
			cluster := w[1:]
			takesNext := false
			for k := 0; k < len(cluster); k++ {
				switch cluster[k] {
				case 'a', 'd', 'E', 'I', 'L', 'n', 'P', 's':
					if k == len(cluster)-1 {
						takesNext = true
					}
					k = len(cluster)
				case '0', 'e', 'i', 'o', 'p', 'r', 't', 'x':
				default:
					return j, false
				}
			}
			if takesNext {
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
		if containsUnknown(words[1:]) {
			return "", unknownPayload
		}
		return strings.Join(words[1:], " "), literalPayload
	}
	if base := path.Base(words[0]); shellPrograms[base] {
		payload, state, _, _ := parseShellOptions(words[1:], base == "fish")
		return payload, state
	}
	return "", noPayload
}

// parseShellOptions reads a shell's options up to its first operand. It returns
// the `-c` command string (the first operand when `c` is set), whether an operand
// is present (a script file otherwise), and whether `-s` asks for stdin. `-o` and
// `-O` take an argument, alone or attached (`-co NAME`); an option it does not
// know comes back unknown, so the caller refuses rather than guesses.
func parseShellOptions(words []string, fish bool) (string, payloadState, bool, bool) {
	hasC := false
	hasS := false
	for i := 0; i < len(words); i++ {
		w := words[i]
		if w == "--" {
			if i+1 < len(words) {
				if hasC {
					return shellPayloadWord(words[i+1])
				}
				if isStdinOperand(words[i+1]) {
					return "", noPayload, false, true
				}
				return "", noPayload, true, hasS
			}
			break
		}
		if strings.HasPrefix(w, "--") {
			name, value, hasValue := strings.Cut(strings.TrimPrefix(w, "--"), "=")
			if fish && (name == "command" || name == "init-command") {
				if hasValue {
					return shellPayloadWord(value)
				}
				hasC = true
				continue
			}
			switch name {
			case "rcfile", "init-file":
				if !hasValue {
					i++
				}
			case "login", "noprofile", "norc", "posix", "verbose", "version", "help",
				"restricted", "debugger", "dump-strings", "dump-po-strings", "noediting":
			default:
				return "", unknownPayload, false, false
			}
			continue
		}
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			cluster := w[1:]
			known := "abefhiklmnprstuvxBCEHPT"
			if fish {
				known = "nliPNhv"
			}
			for k := 0; k < len(cluster); k++ {
				ch := cluster[k]
				switch {
				case ch == 'c':
					hasC = true
				case ch == 'C' && fish:
					// fish -C runs a command string.
					hasC = true
				case ch == 's' && !fish:
					hasS = true
				case (ch == 'o' || ch == 'O') && !fish:
					if k == len(cluster)-1 {
						i++ // its argument is the next word
					}
					k = len(cluster) // the rest of the cluster is the argument
				case strings.IndexByte(known, ch) >= 0:
				default:
					return "", unknownPayload, false, false
				}
			}
			continue
		}
		if hasC {
			return shellPayloadWord(w)
		}
		if isStdinOperand(w) {
			return "", noPayload, false, true
		}
		return "", noPayload, true, hasS
	}
	return "", noPayload, false, hasS
}

// isStdinOperand reports a script operand that is standard input.
func isStdinOperand(word string) bool {
	return word == "-" || word == "/dev/stdin" || strings.HasPrefix(word, "/dev/fd/") ||
		strings.HasPrefix(word, "/proc/self/fd/")
}

func shellPayloadWord(word string) (string, payloadState, bool, bool) {
	if isUnknownWord(word) {
		return "", unknownPayload, true, false
	}
	return word, literalPayload, true, false
}

// callWrites reads one simple command: the vault-cli call it runs, the shell
// string it runs, or a refusal when either is computed.
func callWrites(words []string, depth int) []FlagWrite {
	u := unwrap(words)
	if u.unknown {
		return []FlagWrite{{Unresolved: true}}
	}
	if u.hasPayload {
		if isUnknownWord(u.payload) {
			return []FlagWrite{{Unresolved: true}}
		}
		if u.viaXargs && hasXargsPlaceholder(words, u.payload) {
			// xargs substitutes its input into the command string (env -S, sudo -s)
			// before the shell runs it, so the string is not the command that runs.
			return []FlagWrite{{Unresolved: true}}
		}
		return flagWrites(u.payload, depth+1)
	}
	if u.index < 0 || u.index >= len(words) {
		return nil
	}
	rest := words[u.index:]
	base := path.Base(rest[0])
	if isUnknownWord(rest[0]) {
		base = unknownWord
	}
	switch base {
	case vaultCLI:
		if u.viaXargs {
			// xargs appends its own arguments to the command it runs.
			return []FlagWrite{{Unresolved: true}}
		}
		if write, ok := parseFlagWrite(rest); ok {
			return []FlagWrite{write}
		}
	case "eval":
		payload, state := shellPayload(rest)
		switch state {
		case unknownPayload:
			return []FlagWrite{{Unresolved: true}}
		case literalPayload:
			if u.viaXargs && hasXargsPlaceholder(words, payload) {
				return []FlagWrite{{Unresolved: true}}
			}
			return flagWrites(payload, depth+1)
		}
	case "bash", "sh", "zsh", "dash", "ksh", "ash", "fish", "csh", "tcsh", "mksh":
		payload, state := shellPayload(rest)
		switch state {
		case unknownPayload:
			return []FlagWrite{{Unresolved: true}}
		case literalPayload:
			if u.viaXargs && hasXargsPlaceholder(words, payload) {
				// xargs substitutes its input into the command string.
				return []FlagWrite{{Unresolved: true}}
			}
			return flagWrites(payload, depth+1)
		}
		if _, _, _, hasS := parseShellOptions(rest[1:], base == "fish"); hasS {
			// `-s` or a /dev/stdin / /dev/fd/N script operand reads the script from stdin.
			return []FlagWrite{{Unresolved: true}}
		}
		if u.viaXargs {
			if _, _, hasOperand, _ := parseShellOptions(rest[1:], false); !hasOperand {
				return []FlagWrite{{Unresolved: true}}
			}
		}
	case unknownWord:
		return unknownProgramWrites(rest, depth, u.viaXargs, words)
	default:
		if base == "source" || base == "." {
			for _, w := range rest[1:] {
				if w == "/dev/stdin" || w == "/dev/fd/0" || w == "-" {
					return []FlagWrite{{Unresolved: true}}
				}
			}
		}
		if code, ok := interpreterCode(base, rest[1:]); ok &&
			(code == unknownWord || code == pureUnknownWord || vaultCLIWord.MatchString(code)) {
			// An interpreter one-liner naming vault-cli can run a flag write the
			// parser cannot read (`python3 -c`, `perl -e`, `awk system()`).
			return []FlagWrite{{Unresolved: true}}
		}
		if base == "find" {
			// find runs a command only through -exec and its variants.
			if slices.ContainsFunc(rest[1:], isFindExecFlag) &&
				(mentionsRunnerCommand(rest[1:]) || containsUnknown(rest[1:])) {
				return []FlagWrite{{Unresolved: true}}
			}
		} else if commandRunners[base] && (mentionsRunnerCommand(rest[1:]) ||
			containsUnknown(rest[1:])) {
			return []FlagWrite{{Unresolved: true}}
		} else if outOfProcessWrites(base, rest[1:]) {
			return []FlagWrite{{Unresolved: true}}
		}
	}
	return nil
}

// outOfProcessWrites reports a command that runs its command in another process
// or machine — ssh's remote command, docker exec/run's container command, and an
// osascript that can run a shell script — naming vault-cli or a shell, or computing
// the command. An unknown host or image name alone is not a flag write.
func outOfProcessWrites(base string, args []string) bool {
	switch base {
	case "ssh":
		if value, ok := sshCommandOption(args); ok {
			// ProxyCommand and LocalCommand run a shell command on this machine.
			valueWords := append([]string{value}, strings.Fields(value)...)
			return mentionsRunnerCommand(valueWords) || containsUnknown(valueWords)
		}
		remote, ok := sshRemoteCommand(args)
		if !ok {
			return true
		}
		return len(remote) > 0 && (mentionsRunnerCommand(remote) || containsUnknown(remote))
	case "docker":
		cmd, ok := dockerCommand(args)
		if !ok {
			return true
		}
		return len(cmd) > 0 && (mentionsRunnerCommand(cmd) || containsUnknown(cmd))
	case "osascript":
		return mentionsRunnerCommand(args) || containsUnknown(args)
	}
	return false
}

// sshShortArgument lists ssh's short options that take an argument.
const sshShortArgument = "BbcDEeFIiJLlmOopQRSWw"

// sshCommandOption returns the command string of an ssh -o ProxyCommand or
// -o LocalCommand option, which ssh runs locally through a shell.
func sshCommandOption(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		w := args[i]
		var option string
		switch {
		case w == "-o" && i+1 < len(args):
			option = args[i+1]
		case strings.HasPrefix(w, "-o") && len(w) > 2:
			option = w[2:]
		default:
			continue
		}
		lower := strings.ToLower(option)
		for _, name := range []string{"proxycommand", "localcommand"} {
			if !strings.HasPrefix(lower, name) {
				continue
			}
			value := strings.TrimSpace(option[len(name):])
			value = strings.TrimPrefix(value, "=")
			return value, true
		}
	}
	return "", false
}

// sshRemoteCommand returns the remote command words of an ssh call: the words
// after the destination. It reports false for an option it does not know.
func sshRemoteCommand(args []string) ([]string, bool) {
	i := 0
	for i < len(args) {
		w := args[i]
		if w == "--" {
			i++
			break
		}
		if !strings.HasPrefix(w, "-") || w == "-" {
			break
		}
		if strings.HasPrefix(w, "--") {
			return nil, false
		}
		cluster := w[1:]
		takesNext := false
		for k := 0; k < len(cluster); k++ {
			ch := cluster[k]
			if strings.IndexByte(sshShortArgument, ch) >= 0 {
				takesNext = k == len(cluster)-1
				break
			}
			if strings.IndexByte("46AaCfGgKkMNnqsTtVvXxYy", ch) < 0 {
				return nil, false
			}
		}
		if takesNext {
			i += 2
		} else {
			i++
		}
	}
	if i >= len(args) {
		return nil, true
	}
	i++ // the destination
	if i >= len(args) {
		return nil, true
	}
	return args[i:], true
}

// dockerCommand returns the command words of a docker call that runs a command
// (exec, run, compose exec/run). It reports false for a global option it does
// not know.
func dockerCommand(args []string) ([]string, bool) {
	i := 0
	for i < len(args) {
		w := args[i]
		switch {
		case w == "--":
			i++
		case w == "-H" || w == "-c" || w == "-l" || w == "--host" || w == "--context" ||
			w == "--config" || w == "--log-level" || w == "--tlscacert" || w == "--tlscert" ||
			w == "--tlskey":
			i += 2
			continue
		case strings.HasPrefix(w, "-"):
			if strings.HasPrefix(w, "--") {
				name, _, hasValue := strings.Cut(strings.TrimPrefix(w, "--"), "=")
				switch name {
				case "host", "context", "config", "log-level", "tlscacert", "tlscert", "tlskey":
					if hasValue {
						i++
					} else {
						i += 2
					}
					continue
				case "debug", "tls", "tlsverify", "version", "help":
					i++
					continue
				}
				return nil, false
			}
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return nil, true
	}
	sub := args[i]
	rest := args[i+1:]
	switch sub {
	case "exec", "run":
		return rest, true
	case "compose":
		for _, w := range rest {
			if w == "exec" || w == "run" {
				return rest, true
			}
		}
		return nil, true
	}
	return nil, true
}

// isAliasCall reports a call that defines an alias, directly or through a wrapper
// (`command alias`, `builtin alias`).
func isAliasCall(words []string) bool {
	if len(words) == 0 {
		return false
	}
	if path.Base(words[0]) == "alias" {
		return true
	}
	u := unwrap(words)
	if u.hasPayload || u.unknown || u.index < 0 || u.index >= len(words) {
		return false
	}
	return path.Base(words[u.index]) == "alias"
}

// hasXargsPlaceholder reports a shell command string carrying an xargs
// placeholder: xargs substitutes its input into the string before the shell runs
// it, so the string is not the command that actually runs.
func hasXargsPlaceholder(words []string, payload string) bool {
	if strings.Contains(payload, "{}") {
		return true
	}
	for i, w := range words {
		if (w == "-I" || w == "-i" || w == "--replace") && i+1 < len(words) &&
			words[i+1] != "" && strings.Contains(payload, words[i+1]) {
			return true
		}
		if strings.HasPrefix(w, "--replace=") && strings.Contains(payload, strings.TrimPrefix(w, "--replace=")) {
			return true
		}
		if strings.HasPrefix(w, "-I") && len(w) > 2 && strings.Contains(payload, w[2:]) {
			return true
		}
	}
	return false
}

// callChangesDir reports a call that changes the working directory: cd, pushd,
// popd, eval, source or `.` as the command (also behind command/builtin/exec), and
// the chdir options of env (`-C`, `--chdir`) and sudo (`-D`, `--chdir`), also
// behind another wrapper (`timeout 5 env -C /tmp vault-cli …`).
func callChangesDir(words []string) bool {
	if len(words) == 0 {
		return false
	}
	u := unwrap(words)
	limit := len(words)
	if !u.hasPayload && !u.unknown && u.index >= 0 && u.index < len(words) {
		limit = u.index
	}
	for i := 0; i < limit; i++ {
		switch path.Base(words[i]) {
		case "env":
			for _, w := range words[i+1 : limit] {
				if w == "--chdir" || strings.HasPrefix(w, "--chdir=") ||
					shortClusterHas(w, 'C') {
					return true
				}
			}
		case "sudo", "doas":
			for _, w := range words[i+1 : limit] {
				if w == "--chdir" || strings.HasPrefix(w, "--chdir=") ||
					shortClusterHas(w, 'D') {
					return true
				}
			}
		}
	}
	if u.hasPayload || u.unknown || u.index < 0 || u.index >= len(words) {
		return false
	}
	start := u.index
	if path.Base(words[start]) == "builtin" && start+1 < len(words) {
		start++
	}
	switch path.Base(words[start]) {
	case "cd", "pushd", "popd", "eval", "source", ".":
		return true
	}
	return false
}

// shortClusterHas reports a single-dash short-option cluster containing letter
// (`-C`, `-Cdir`, `-iC`). A long option is not a cluster.
func shortClusterHas(word string, letter byte) bool {
	return strings.HasPrefix(word, "-") && !strings.HasPrefix(word, "--") &&
		strings.IndexByte(word[1:], letter) >= 0
}

// skipTime skips GNU time's options and returns the index of the command it runs.
// An option it does not know comes back false.
func skipTime(words []string, j int) (int, bool) {
	for j < len(words) {
		w := words[j]
		switch {
		case w == "--":
			return j + 1, true
		case w == "-f" || w == "--format" || w == "-o" || w == "--output":
			j += 2
		case strings.HasPrefix(w, "--format=") || strings.HasPrefix(w, "--output="):
			j++
		case w == "-a" || w == "--append" || w == "-p" || w == "--portability" ||
			w == "-v" || w == "--verbose" || w == "-q" || w == "--quiet" ||
			w == "-V" || w == "--version":
			j++
		case strings.HasPrefix(w, "--"):
			return j, false
		case strings.HasPrefix(w, "-") && len(w) > 1:
			cluster := w[1:]
			takesNext := false
			ok := true
			for k := 0; k < len(cluster); k++ {
				switch cluster[k] {
				case 'a', 'p', 'v', 'q', 'V':
				case 'f', 'o':
					if k == len(cluster)-1 {
						takesNext = true
					}
					k = len(cluster)
				default:
					ok = false
				}
			}
			if !ok {
				return j, false
			}
			if takesNext {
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

// hasProcSubstShell reports a shell call with a process-substitution argument
// (`bash <(…)`): the script comes from a command this parser does not read.
func hasProcSubstShell(words []string, call *syntax.CallExpr) bool {
	u := unwrap(words)
	if u.index < 0 || u.index >= len(words) {
		return false
	}
	if !shellPrograms[path.Base(words[u.index])] && !isUnknownWord(words[u.index]) {
		return false
	}
	found := false
	for _, arg := range call.Args {
		syntax.Walk(arg, func(node syntax.Node) bool {
			if _, ok := node.(*syntax.ProcSubst); ok {
				found = true
			}
			return !found
		})
	}
	return found
}

// commandRunners run the command they are given, as words or as a -c string, and
// are not unwrapped one by one: when their arguments name vault-cli or a shell,
// the call is refused.
var commandRunners = map[string]bool{
	"watch": true, "su": true, "script": true, "parallel": true, "flock": true,
	"taskset": true, "ionice": true, "chrt": true, "runuser": true, "strace": true,
	"ltrace": true, "unbuffer": true, "chronic": true, "busybox": true, "find": true,
	"source": true, ".": true, "builtin": true, "trap": true,
}

// interpreterCodeFlags maps an interpreter to the option that carries its inline
// code. An interpreter's script file operand is a script file, not read.
var interpreterCodeFlags = map[string]byte{
	"python": 'c', "python2": 'c', "python3": 'c', "perl": 'e', "ruby": 'e',
	"node": 'e', "nodejs": 'e', "php": 'r', "lua": 'e',
}

// interpreterCode returns the inline code an interpreter runs from the command
// line: the argument of its code option (`python3 -c`, `perl -e`, `php -r`) or,
// for awk, the program word. A script file operand is not code.
func interpreterCode(base string, args []string) (string, bool) {
	if base == "awk" || base == "gawk" || base == "mawk" || base == "nawk" {
		for i := 0; i < len(args); i++ {
			w := args[i]
			switch {
			case w == "-f" || w == "--file":
				return "", false // the program is in a script file
			case w == "-F" || w == "-v" || w == "--field-separator" || w == "--assign":
				i++
			case strings.HasPrefix(w, "-"):
			default:
				return w, true
			}
		}
		return "", false
	}
	letter, ok := interpreterCodeFlags[base]
	if !ok {
		return "", false
	}
	for i := 0; i < len(args); i++ {
		w := args[i]
		if !strings.HasPrefix(w, "-") || strings.HasPrefix(w, "--") {
			continue
		}
		k := strings.IndexByte(w[1:], letter)
		if k < 0 {
			continue
		}
		if rest := w[2+k:]; rest != "" {
			return rest, true
		}
		if i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

// isFindExecFlag reports a find option that runs a command.
func isFindExecFlag(word string) bool {
	switch word {
	case "-exec", "-execdir", "-ok", "-okdir":
		return true
	}
	return false
}

func mentionsRunnerCommand(words []string) bool {
	for _, w := range words {
		if strings.Contains(w, vaultCLI) || shellPrograms[path.Base(w)] {
			return true
		}
	}
	return false
}

// unknownProgramWrites covers a command whose program the shell computes. It may
// be vault-cli or a shell, so a flag write behind it is refused.
func unknownProgramWrites(words []string, depth int, viaXargs bool, whole []string) []FlagWrite {
	if len(words) == 1 {
		// A bare computed word can be a whole command line.
		return []FlagWrite{{Unresolved: true}}
	}
	next := path.Base(words[1])
	if next == vaultCLI || shellPrograms[next] || isUnknownWord(words[1]) {
		// The computed word can be empty, leaving the next word as the program.
		return []FlagWrite{{Unresolved: true}}
	}
	if words[1] == "eval" {
		// The computed word can be empty, leaving eval as the program.
		if w := evalWords(words[2:], viaXargs, whole, depth); w != nil {
			return w
		}
	}
	// The program may be a shell: read its options the same way. It is computed,
	// so it may be a fish shell, whose -C carries a command string too.
	shells := []bool{false}
	if len(words) > 1 && shortFlagWord(words[1], 'C') {
		shells = append(shells, true)
	}
	for _, fish := range shells {
		payload, state, _, _ := parseShellOptions(words[1:], fish)
		switch state {
		case unknownPayload:
			return []FlagWrite{{Unresolved: true}}
		case literalPayload:
			if viaXargs && hasXargsPlaceholder(whole, payload) {
				return []FlagWrite{{Unresolved: true}}
			}
			return flagWrites(payload, depth+1)
		}
	}
	// The computed word can be empty or a wrapper, leaving any later word as the
	// program: read a shell or vault-cli word wherever it appears (`$CMD 5 bash -c …`).
	for i := 2; i < len(words); i++ {
		base := path.Base(words[i])
		if base == vaultCLI {
			return []FlagWrite{{Unresolved: true}}
		}
		if base == "eval" {
			if w := evalWords(words[i+1:], viaXargs, whole, depth); w != nil {
				return w
			}
			continue
		}
		if !shellPrograms[base] {
			continue
		}
		payload, state, _, _ := parseShellOptions(words[i+1:], base == "fish")
		switch state {
		case unknownPayload:
			return []FlagWrite{{Unresolved: true}}
		case literalPayload:
			if viaXargs && hasXargsPlaceholder(whole, payload) {
				return []FlagWrite{{Unresolved: true}}
			}
			return flagWrites(payload, depth+1)
		}
	}
	for i := 1; i+1 < len(words); i++ {
		kind, verb := words[i], words[i+1]
		kindMatch := kind == "task" || kind == "goal" || kind == "topic" || isUnknownWord(kind)
		verbMatch := verb == "set" || verb == "clear" || isUnknownWord(verb)
		if kindMatch && verbMatch {
			return []FlagWrite{{Unresolved: true}}
		}
	}
	for _, w := range words[1:] {
		if w == "set" || w == "clear" || isFlagField(w) {
			return []FlagWrite{{Unresolved: true}}
		}
	}
	return nil
}

// evalWords reads the command string an eval call runs: its arguments joined.
func evalWords(words []string, viaXargs bool, whole []string, depth int) []FlagWrite {
	if len(words) == 0 {
		return nil
	}
	if containsUnknown(words) {
		return []FlagWrite{{Unresolved: true}}
	}
	payload := strings.Join(words, " ")
	if viaXargs && hasXargsPlaceholder(whole, payload) {
		return []FlagWrite{{Unresolved: true}}
	}
	return flagWrites(payload, depth+1)
}

// parseFlagWrite reads one vault-cli call.
func parseFlagWrite(words []string) (FlagWrite, bool) {
	var write FlagWrite
	var operands []string
	help := false
	for i := 1; i < len(words); i++ {
		word := words[i]
		if word == "--" {
			operands = append(operands, words[i+1:]...)
			break
		}
		if !strings.HasPrefix(word, "-") || word == "-" {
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
		case "--help", "-h":
			if !inline || isTruthy(value) {
				help = true
			}
		case "--vault":
			write.Unresolved = write.Unresolved || isUnknownWord(value)
			write.Globals = append(write.Globals, name, value)
		case "--config":
			// The provenance read would use this config too, and a config the
			// command can write could point that read at another vault.
			write.Unresolved = true
		case "--by":
			write.Unresolved = write.Unresolved || isUnknownWord(value)
			write.By = value
		}
	}
	if help {
		// `--help` prints help and runs nothing.
		return FlagWrite{}, false
	}
	if slices.Contains(words[1:], unknownWord) {
		// An unquoted expansion, glob or brace expansion in the arguments can
		// stand for anything the shell expands it to.
		write.Unresolved = true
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
	case "task", "goal", "topic":
	case unknownWord, quotedUnknownWord, pureUnknownWord:
		// An expansion can stand for the kind: the call cannot be read.
		write.Unresolved = true
		return write, true
	default:
		return FlagWrite{}, false
	}
	switch verb {
	case "set", "clear":
	case unknownWord, quotedUnknownWord, pureUnknownWord:
		// `task "$@"` in a wrapper function hides the verb and all that follows.
		write.Unresolved = true
		return write, true
	case "":
		if isUnknownWord(kind) {
			// `vault-cli $CMD` hides the kind and verb in one word.
			write.Unresolved = true
			return write, true
		}
		return FlagWrite{}, false
	default:
		return FlagWrite{}, false
	}
	if write.Page == unknownWord || field == unknownWord {
		// An unquoted expansion can split into several words and shift the field.
		write.Unresolved = true
		return write, true
	}
	if isUnknownWord(field) {
		// The field is computed (a quoted expansion): it could be the flag.
		write.Unresolved = true
		return write, true
	}
	if !isFlagField(field) {
		// A literal field that is not the flag or its provenance: this call
		// cannot change a flag, whatever page it names.
		return FlagWrite{}, false
	}
	if isUnknownWord(write.Page) {
		// The page is computed (a quoted expansion): a flag write on it cannot be
		// read, so it is refused.
		write.Unresolved = true
		return write, true
	}
	if field == "flag_set_by" || field == "flag_set_at" {
		// The provenance is written only together with the flag (`--by`); a direct
		// write could downgrade the operator's flag and is always refused.
		write.Unresolved = true
		write.DirectProvenance = true
		return write, true
	}
	if verb == "set" {
		value := operand(4)
		write.Unresolved = write.Unresolved || isUnknownWord(value)
		if isTruthy(value) {
			// The repo's YAML truth sets for task, goal and topic flags.
			write.AsOperator = isOperatorActor(write.By)
		}
	}
	return write, true
}

// isTruthy reports a value the repo's YAML truth sets read as true.
func isTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "yes", "on", "y", "1":
		return true
	}
	return false
}

// isFlagField reports a field that holds the flag or its provenance.
func isFlagField(field string) bool {
	switch field {
	case "flag", "flag_set_by", "flag_set_at":
		return true
	}
	return false
}
