// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"strings"
	"unicode"

	"github.com/bborbe/claude-supervisor/pkg/hook"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// Action is a policy rule's verdict.
type Action string

const (
	// ActionAllow lets the tool run without a manager.
	ActionAllow Action = "allow"
	// ActionDeny refuses the tool without a manager.
	ActionDeny Action = "deny"
	// ActionEscalate leaves the park for the manager.
	ActionEscalate Action = "escalate"
)

// Rule is one declarative approval rule.
//
// The field set mirrors the supervisor's `policy.json` exactly, because the
// policy file format is out of this slice's scope: only the deciding process
// moves, so a file written for the node server must evaluate here identically.
type Rule struct {
	Tool   string `json:"tool"`
	Match  string `json:"match"`
	Action Action `json:"action"`
	// MatchType selects the matcher. Empty keeps the historical substring
	// behaviour; "command" makes Match a whole-token prefix of a Bash command.
	MatchType string `json:"matchType"`
}

// Verdict is what the policy decided about one request.
type Verdict struct {
	Action Action
	Key    string
	// Rule is the rule that decided, or nil when nothing matched and the
	// request escalated. A synthetic rule is reported for a chained Bash
	// command allowed segment by segment.
	Rule *Rule
}

// MatchedRule is the `matched_rule` string a permissions record carries.
//
// It is `"<tool>:<match>"` or nil, the same shape the node server writes, so a
// record from either process is comparable in one log.
func (v Verdict) MatchedRule() *string {
	if v.Rule == nil {
		return nil
	}
	matched := v.Rule.Tool + ":" + v.Rule.Match
	return &matched
}

// InputKey is the value a rule matches against.
//
// Raw tool input is useless for mining — every Write differs — so it is
// normalized to the one field a rule could actually name.
func InputKey(input map[string]any) string {
	for _, field := range []string{"file_path", "path", "command", "pattern", "url"} {
		value, ok := input[field]
		if !ok {
			continue
		}
		if text, ok := value.(string); ok {
			return text
		}
	}
	return ""
}

// hasShellMetacharacter reports whether the command carries anything that lets
// a second command ride along, plus redirection.
//
// A substring rule cannot see these: `match: "ls "` is contained in
// `rm -rf ~/Documents && ls `, so an allow written that way is a universal
// bypass.
func hasShellMetacharacter(command string) bool {
	for _, r := range command {
		switch r {
		case ';', '&', '|', '`', '<', '>', '\n', '(', ')', '{', '}':
			return true
		}
	}
	return false
}

// hasNonShellWhitespace reports whether the command carries whitespace the shell
// does not split on.
//
// The shell splits on space and tab only. unicode.IsSpace also matches U+00A0
// and other Unicode spaces, which bash keeps INSIDE a word — so `ls<U+00A0>x`
// would read as `ls` here while bash looks up a program literally named
// `ls<U+00A0>x`.
func hasNonShellWhitespace(command string) bool {
	for _, r := range command {
		if r == ' ' || r == '\t' {
			continue
		}
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

// isEnvAssignment reports whether the first token picks the environment.
//
// `PATH=/tmp/evil ls` runs /tmp/evil/ls, and `LD_PRELOAD=/tmp/x.so ls` loads
// attacker code into a genuine `ls`, so an assignment is refused rather than
// skipped.
func isEnvAssignment(token string) bool {
	index := strings.IndexByte(token, '=')
	if index <= 0 {
		return false
	}
	// A variable name cannot start with a digit: bash reads `1=x` as a command
	// word, not an assignment, so it is not inert.
	if !isLetterOrUnderscore(rune(token[0])) {
		return false
	}
	for position, r := range token {
		if position == index {
			return true
		}
		if !isIdentifierRune(r) {
			return false
		}
	}
	return false
}

func isLetterOrUnderscore(r rune) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// isAssignmentSegment reports whether a segment is nothing but variable
// assignments, which run no program on their own.
//
// It is deliberately NOT "the segment starts with an assignment". `PATH=/tmp/evil ls`
// sets the environment of the program it runs, so it stays refused — only a
// segment whose every token is an assignment is inert.
//
// A segment carrying a shell metacharacter is refused even when it parses as an
// assignment, because `F=$(date)` runs `date` while looking like a variable set.
//
// ⚠️ An assignment still poisons the shell for the segments AFTER it in the same
// command: `PATH=/tmp/evil; ls` runs /tmp/evil/ls through an allowed `ls`. So a
// variable that steers program resolution or shell behaviour is refused here,
// however inert the assignment looks on its own.
func isAssignmentSegment(segment string) bool {
	if hasShellMetacharacter(segment) {
		return false
	}
	tokens := strings.FieldsFunc(segment, func(r rune) bool {
		return r == ' ' || r == '\t'
	})
	if len(tokens) == 0 {
		return false
	}
	for _, token := range tokens {
		if !isEnvAssignment(token) {
			return false
		}
		name := token[:strings.IndexByte(token, '=')]
		if dangerousAssignmentVars[name] || strings.HasPrefix(name, "GIT_CONFIG_") {
			return false
		}
	}
	return true
}

// dangerousAssignmentVars are the variables a later segment's program
// resolution or shell behaviour reads. Setting one can turn an allowed command
// into a different program, so the assignment is not inert.
var dangerousAssignmentVars = map[string]bool{
	"PATH": true, "IFS": true, "BASH_ENV": true, "ENV": true,
	"SHELLOPTS": true, "BASHOPTS": true, "PS4": true, "PROMPT_COMMAND": true,
	"LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true, "GCONV_PATH": true,
	"DYLD_INSERT_LIBRARIES": true, "DYLD_LIBRARY_PATH": true,
	"GIT_EXEC_PATH": true, "GIT_CONFIG": true, "GIT_CONFIG_GLOBAL": true,
	"GIT_CONFIG_SYSTEM": true, "GIT_CONFIG_COUNT": true,
	"GIT_DIR": true, "GIT_WORK_TREE": true,
	"GIT_SSH": true, "GIT_SSH_COMMAND": true, "GIT_ASKPASS": true,
	"GIT_EXTERNAL_DIFF": true, "GIT_PAGER": true, "PAGER": true,
	"EDITOR": true, "VISUAL": true, "HOME": true, "XDG_CONFIG_HOME": true,
}

// engineRefusedGitSubcommands are read-only by git's own definition but refused
// by the policy engine. `status` runs `core.fsmonitor` from the repository's own
// config, and the diff/pager family (log, show, diff, blame) runs
// `diff.external`, `textconv` and `core.pager` from it — config a worker able to
// write .git/config controls. The hook keeps its own behaviour; this set belongs
// to the policy engine alone.
var engineRefusedGitSubcommands = map[string]bool{
	"status": true, "log": true, "show": true, "diff": true, "blame": true,
	// ls-remote resolves a remote from the repository's own config, which can
	// name a helper or an ext:: transport.
	"ls-remote": true,
}

// gitShapeAllows reports whether a segment is a read-only git call under roots.
//
// The shape guard inspects raw tokens, so a token the shell would rewrite is
// refused here: `git -C <root> show "--output=/tmp/x"` and the backslash and
// `$var` spellings reach git as `--output=...` while looking like plain words to
// the blocklist.
//
// `-C` is required. Without it the guard trusts the cwd, and a preceding `cd`
// in the same command moves the shell's cwd without changing the cwd this
// function is handed.
func gitShapeAllows(segment string, cwd string, roots []string) bool {
	tokens := CommandTokens(segment)
	if len(tokens) < 3 || tokens[0] != "git" || tokens[1] != "-C" {
		return false
	}
	for _, token := range tokens {
		// A glob expands at run time, so a `-C` operand or argument that looks
		// bounded here can resolve elsewhere when the shell expands it.
		if strings.ContainsAny(token, "$`\"'\\*?[]") {
			return false
		}
	}
	if sub, _, ok := permissiontier.GitSub(tokens); !ok || engineRefusedGitSubcommands[sub] {
		return false
	}
	return hook.GitShapeAllows(tokens[1:], cwd, roots)
}

// isIdentifierRune is the character class an environment variable name may use
// after its first character.
func isIdentifierRune(r rune) bool {
	return isLetterOrUnderscore(r) || (r >= '0' && r <= '9')
}

// CommandTokens returns the command's space/tab-separated tokens, or nil when
// the command is compound, carries an environment assignment, or contains
// whitespace the shell would not split on — any of which makes it unsafe to
// match on at all.
func CommandTokens(command string) []string {
	if hasShellMetacharacter(command) || hasNonShellWhitespace(command) {
		return nil
	}
	tokens := strings.FieldsFunc(command, func(r rune) bool {
		return r == ' ' || r == '\t'
	})
	if len(tokens) == 0 {
		return nil
	}
	if isEnvAssignment(tokens[0]) {
		return nil
	}
	return tokens
}

// RuleMatches reports whether one rule decides the given request.
func RuleMatches(rule Rule, toolName string, key string, cwd string) bool {
	if rule.Tool != "*" && rule.Tool != toolName {
		return false
	}
	if rule.MatchType == "command" {
		return commandPrefixMatches(rule.Match, key)
	}
	return plainMatchMatches(rule.Match, key, cwd)
}

// commandPrefixMatches is the anchored matcher.
//
// `match` is a whole-token PREFIX of the command: `git status` matches
// `git status -sb` but not `git push`, and a compound or env-prefixed command
// never matches. Only the prefix is anchored, so a prefix is listed only when
// every extension of it is read-only.
func commandPrefixMatches(match string, key string) bool {
	tokens := CommandTokens(key)
	if tokens == nil {
		return false
	}
	if match == "*" {
		return true
	}
	prefix := strings.Fields(strings.TrimSpace(match))
	if len(prefix) == 0 || len(prefix) > len(tokens) {
		return false
	}
	for index := range prefix {
		if tokens[index] != prefix[index] {
			return false
		}
	}
	return true
}

// plainMatchMatches is the historical matcher: `*`, `cwd`, or a substring.
func plainMatchMatches(match string, key string, cwd string) bool {
	if match == "*" {
		return true
	}
	if match == "cwd" {
		// Compare on a path BOUNDARY, not a raw string prefix: `/work/repo-2/x`
		// starts with `/work/repo` but is a sibling directory.
		if key == "" || cwd == "" {
			return false
		}
		base := cwd
		if !strings.HasSuffix(base, "/") {
			base += "/"
		}
		return key == cwd || strings.HasPrefix(key, base)
	}
	return strings.Contains(key, match)
}

// harmlessRedirects are the stderr discards that change no file and run nothing.
var harmlessRedirects = map[string]struct{}{
	"2>/dev/null": {},
	"2>&1":        {},
}

// CommandSegments returns the segments of a chained command — split on `&&`,
// `||`, `;` and `|` — each with its harmless redirects removed, or nil when any
// segment is empty.
//
// Splitting ignores quoting on purpose: a separator inside quotes only yields
// extra, stranger segments, each of which must still pass the anchored match on
// its own, so mis-splitting can refuse a command but never allow one the shell
// would run differently.
func CommandSegments(command string) []string {
	raw := splitCommand(command)
	if len(raw) < 2 {
		return nil
	}
	segments := make([]string, 0, len(raw))
	for _, segment := range raw {
		tokens := strings.FieldsFunc(segment, func(r rune) bool {
			return r == ' ' || r == '\t'
		})
		kept := make([]string, 0, len(tokens))
		for _, token := range tokens {
			if _, ok := harmlessRedirects[token]; ok {
				continue
			}
			kept = append(kept, token)
		}
		joined := strings.TrimSpace(strings.Join(kept, " "))
		if joined == "" {
			return nil
		}
		segments = append(segments, joined)
	}
	return segments
}

// splitCommand splits on the four shell separators, longest first so `&&` and
// `||` are not read as two single-character separators.
func splitCommand(command string) []string {
	segments := make([]string, 0, 2)
	start := 0
	for index := 0; index < len(command); index++ {
		if strings.HasPrefix(command[index:], "&&") || strings.HasPrefix(command[index:], "||") {
			segments = append(segments, command[start:index])
			index++
			start = index + 1
			continue
		}
		if command[index] == ';' || command[index] == '|' {
			segments = append(segments, command[start:index])
			start = index + 1
		}
	}
	return append(segments, command[start:])
}

// isCatchAll reports whether the deciding rule is only the generic fallthrough.
//
// Only that verdict may be revisited segment by segment; a rule that named the
// command — a deny, or an escalate the owner wrote on purpose — always stands.
func isCatchAll(rule *Rule) bool {
	if rule == nil {
		return true
	}
	return rule.Match == "*" && rule.MatchType == "" && rule.Action == ActionEscalate
}

// allSegmentsAnchoredAllow reports whether every segment of a chained Bash
// command is allowed by an anchored rule.
//
// Substring allows never count here: they are the rules composition smuggles
// past, which is why the anchored mode exists.
func allSegmentsAnchoredAllow(rules []Rule, toolName string, key string, cwd string, roots []string) bool {
	segments := CommandSegments(key)
	if segments == nil {
		return false
	}
	for _, segment := range segments {
		// A segment that is nothing but variable assignments runs no program.
		if isAssignmentSegment(segment) {
			continue
		}
		verdict := decideWhole(rules, toolName, segment, cwd)
		if verdict.Action == ActionAllow && verdict.Rule != nil && verdict.Rule.MatchType == "command" {
			continue
		}
		// Only the generic catch-all escalation may be revisited by the shape
		// path. An explicit deny, or an escalate the owner wrote on purpose,
		// stands — otherwise a rule naming a read-only git subcommand would be
		// silently overridden by the shape fallback.
		if !isCatchAll(verdict.Rule) {
			return false
		}
		// A read-only git shape no prefix rule can express: `git -C <dir> grep`
		// has its subcommand three tokens in, past the anchored matcher's reach.
		if gitShapeAllows(segment, cwd, roots) {
			continue
		}
		return false
	}
	return true
}

// decideWhole returns the first rule that matches, or an escalate verdict.
func decideWhole(rules []Rule, toolName string, key string, cwd string) Verdict {
	for index := range rules {
		if RuleMatches(rules[index], toolName, key, cwd) {
			return Verdict{Action: rules[index].Action, Key: key, Rule: &rules[index]}
		}
	}
	return Verdict{Action: ActionEscalate, Key: key}
}

// Decide evaluates one request against the ordered rule list.
//
// First match wins; the caller orders per-spawn rules before the user overlay
// before the bundled defaults, so the overlay semantics live at the call site. A
// Bash command that only the catch-all escalated gets a second look: as a
// read-only git shape, and then segment by segment.
func Decide(rules []Rule, toolName string, input map[string]any, cwd string) Verdict {
	return DecideUnder(rules, toolName, input, cwd, hook.DefaultGitRoots())
}

// DecideUnder is Decide with an explicit read-only git root set.
//
// Roots bound where a `git -C <dir>` may point: a shape is read-only only when
// the directory it reads resolves under one of them.
func DecideUnder(
	rules []Rule,
	toolName string,
	input map[string]any,
	cwd string,
	roots []string,
) Verdict {
	key := InputKey(input)
	whole := decideWhole(rules, toolName, key, cwd)
	if toolName != "Bash" || whole.Action != ActionEscalate || !isCatchAll(whole.Rule) {
		return whole
	}
	if gitShapeAllows(key, cwd, roots) {
		return Verdict{
			Action: ActionAllow,
			Key:    key,
			Rule:   &Rule{Tool: "Bash", Match: "git-shape", MatchType: "git-shape", Action: ActionAllow},
		}
	}
	if allSegmentsAnchoredAllow(rules, toolName, key, cwd, roots) {
		return Verdict{
			Action: ActionAllow,
			Key:    key,
			Rule:   &Rule{Tool: "Bash", Match: "segments", MatchType: "segments", Action: ActionAllow},
		}
	}
	return whole
}

// OverlayRules places an override ahead of a base set.
//
// Overlay rather than replace: first match wins, so a rule in the override beats
// any later one, while the base set still covers whatever the override does not
// name — a permissive override must not silently drop the `rm -rf` deny along
// with it. Full replacement stays reachable: end the override with a
// `{"tool":"*","match":"*","action":"escalate"}` catch-all.
func OverlayRules(override []Rule, base []Rule) []Rule {
	merged := make([]Rule, 0, len(override)+len(base))
	merged = append(merged, override...)
	merged = append(merged, base...)
	return merged
}
