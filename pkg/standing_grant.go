// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DefaultStandingPermissionStoreDir returns where claude-supervisor's
// `scripts/standing-permission.py` writes a grant: the service state root
// `$XDG_STATE_HOME/claude-supervisor/standing-permissions`, else
// `~/.local/state/claude-supervisor/standing-permissions`.
//
// ⚠️ It is that script's directory, not a second store. The asking half writes
// `<key>.json` here; this reader is the consuming half, so the shape is the
// script's (`load_grant`) verbatim rather than a new schema.
//
// ⚠️ A function, not a var resolved at init: the Python writer honours
// `XDG_STATE_HOME` per call, and a value frozen at package init would have the
// two halves disagree whenever the variable is set or changed in-process.
func DefaultStandingPermissionStoreDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "claude-supervisor", "standing-permissions")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor", "standing-permissions")
}

// LegacyStandingPermissionStoreDir is where the store lived before the move off
// the shared `~/.claude/state` root: `~/.claude/state/standing-permissions`.
//
// The reader falls back to it so a grant written before the move keeps releasing
// its call; the writer only ever writes to the new directory.
func LegacyStandingPermissionStoreDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "standing-permissions")
}

// StandingPermissionDirEnv overrides the store directory. It is the same
// variable `standing-permission.py` reads, so a test or a relocated store points
// both halves at one path.
const StandingPermissionDirEnv = "STANDING_PERMISSION_DIR"

// standingGrantKeyPattern is `standing-permission.py`'s KEY_RE, verbatim: one
// lowercase path segment. The store's own writer refuses anything else, and a
// reader that accepted more would trust a filename the writer never produces.
var standingGrantKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// StandingGrant is one stored standing permission.
//
// The field set is `standing-permission.py`'s `write_grant` body, verbatim.
type StandingGrant struct {
	Key       string `json:"key"`
	Tool      string `json:"tool"`
	Input     string `json:"input"`
	Action    string `json:"action"`
	Form      string `json:"form"`
	CardID    string `json:"card_id"`
	GrantedAt string `json:"granted_at"`
	GrantedBy string `json:"granted_by"`
}

// StandingGrantReader finds a stored grant that covers a parked call.
//
// It reports false for an absent store, an unreadable one, and every unusable
// file — a reader that failed open would release a park no operator answered.
type StandingGrantReader interface {
	Match(ctx context.Context, question Question) (*StandingGrant, bool)
}

// NewStandingGrantStore creates a reader over dir.
//
// An empty dir reads the default store and then, when nothing matches there, the
// legacy one — a grant written before the move off `~/.claude/state` still
// releases its call. An explicit dir (STANDING_PERMISSION_DIR resolved at the
// composition root) is the caller's own choice and gets no fallback: a test or a
// relocated store must never read the operator's real grants. A leading `~` is
// expanded.
func NewStandingGrantStore(dir string) StandingGrantReader {
	dirs := []string{dir}
	if strings.TrimSpace(dir) == "" {
		dirs = []string{
			DefaultStandingPermissionStoreDir(),
			LegacyStandingPermissionStoreDir(),
		}
	}
	expanded := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if e, err := expandHome(d); err == nil {
			d = e
		}
		expanded = append(expanded, d)
	}
	return &standingGrantStore{dirs: expanded}
}

type standingGrantStore struct {
	// dirs are searched in order: the current store first, then the legacy one.
	dirs []string
}

// Match returns the first stored grant that covers the call, or false.
//
// Directories are searched in order, so the current store wins over the legacy
// one; within a directory files are visited in name order, so two grants for the
// same call resolve deterministically. Every file is validated independently:
// one bad entry is skipped, never fatal, and never makes a later good entry
// invisible.
func (s *standingGrantStore) Match(ctx context.Context, question Question) (*StandingGrant, bool) {
	if len(s.dirs) == 0 || question.ToolName == "" {
		return nil, false
	}
	for _, dir := range s.dirs {
		if grant, ok := matchInDir(ctx, dir, question); ok {
			return grant, true
		}
		if ctx.Err() != nil {
			// A cancelled read is "no grant": the park falls through to today's
			// path rather than releasing a call the caller no longer waits on.
			return nil, false
		}
	}
	return nil, false
}

// matchInDir is Match over one directory; an absent or unreadable directory is
// "no grant", not an error — the park falls through to today's path, which is
// the fail-closed direction.
func matchInDir(ctx context.Context, dir string, question Question) (*StandingGrant, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			// A cancelled read is "no grant": the park falls through to today's
			// path rather than releasing a call the caller no longer waits on.
			return nil, false
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		key := strings.TrimSuffix(entry.Name(), ".json")
		if !standingGrantKeyPattern.MatchString(key) {
			// An unknown key shape is not a key this store's writer produces, so
			// the file is ignored rather than trusted.
			continue
		}
		grant, ok := readStandingGrant(filepath.Join(dir, entry.Name()), key)
		if !ok || !grant.covers(question) {
			continue
		}
		return grant, true
	}
	return nil, false
}

// readStandingGrant loads one store file, or reports it unusable.
//
// The fail-closed rules, all of which read as NO GRANT:
//   - the body is not readable or not a JSON object;
//   - the `key` inside disagrees with the filename;
//   - `card_id`, `tool` or `input` is empty — a grant with no provenance, no
//     target or no scope cannot be matched to a call.
func readStandingGrant(path string, key string) (*StandingGrant, bool) {
	raw, err := os.ReadFile(path) //#nosec G304 -- path is this store's own directory entry
	if err != nil {
		return nil, false
	}
	var grant StandingGrant
	if err := json.Unmarshal(raw, &grant); err != nil {
		return nil, false
	}
	if grant.Key != key {
		return nil, false
	}
	if grant.CardID == "" || grant.Tool == "" || grant.Input == "" {
		return nil, false
	}
	return &grant, true
}

// covers reports whether the grant is for exactly this call.
//
// A grant is call-scoped: the key's name alone releases nothing, so a grant for
// one tool+input pair is ignored for any other.
func (g *StandingGrant) covers(question Question) bool {
	if g.Tool != question.ToolName {
		return false
	}
	return standingGrantInputMatches(g.Input, question)
}

// standingGrantInputMatches compares the stored input against the live call.
//
// Bash stores a command SCOPE: the operator's grant card names an action ("run
// npx vitest in the … worktree"), and the worker composes the exact command
// each time — a different test file, a pipe into `grep`, a `2>&1` redirect. An
// exact comparison therefore never matched the calls the grant was written for
// (measured 2026-12-07: zero `decided_by: standing-grant` rows in the whole
// log). The live command must start with the stored text at a word boundary,
// and everything after it may only be the command's own arguments plus a pipe
// into read-only filters — see `bashScopeMatches`.
//
// Every other tool stores the JSON of its input. The JSON side is canonicalized
// on both ends before comparison, so a stored `{"a": 1}` and a live `{"a":1}`
// are the same call — the store's writer and this reader must not disagree on
// whitespace alone.
func standingGrantInputMatches(stored string, question Question) bool {
	if question.ToolName == "Bash" {
		command, ok := question.Input["command"].(string)
		if !ok {
			return false
		}
		return bashScopeMatches(stored, command)
	}
	live, err := json.Marshal(question.Input)
	if err != nil {
		return false
	}
	if canonical, cerr := canonicalJSON(stored); cerr == nil {
		return canonical == string(live)
	}
	return stored == string(live)
}

// bashScopeMatches reports whether live is inside the scope the stored grant
// approved: an exact match, or the stored text as a word-boundary prefix whose
// remainder is the command's own arguments plus a pipe into read-only filters.
func bashScopeMatches(stored string, live string) bool {
	stored = strings.TrimSpace(stored)
	live = strings.TrimSpace(live)
	if stored == "" || live == "" {
		return false
	}
	// The stored text is validated BEFORE the exact-match shortcut: a grant
	// whose own text spans lines or ends inside a quote is not a safe scope,
	// however exactly the live command copies it.
	// A stored scope ending in a separator would match any following command
	// by shape alone.
	if strings.HasSuffix(stored, "&&") || strings.HasSuffix(stored, "||") ||
		strings.HasSuffix(stored, "|") || strings.HasSuffix(stored, ";") ||
		strings.HasSuffix(stored, "&") {
		return false
	}
	// The remainder is parsed with quote state reset, so a stored scope that
	// ends inside a quote (or on a backslash) would let bash see a pipe the
	// matcher reads as literal.
	if !balancedQuotes(stored) || strings.HasSuffix(stored, `\`) {
		return false
	}
	// Shell expansions and ANSI-C quoting are not parsed here, so a stored
	// scope that uses them (or spans lines) cannot be matched safely.
	if strings.ContainsAny(stored, "\n\r") || strings.Contains(stored, "$'") {
		return false
	}
	// A stored scope that ends in a dangling redirect or substitution opener
	// would fuse with whatever the live command appends.
	if strings.HasSuffix(stored, ">") || strings.HasSuffix(stored, "<") ||
		strings.HasSuffix(stored, "$(") || strings.HasSuffix(stored, "`") ||
		strings.HasSuffix(stored, "$") {
		return false
	}
	if stored == live {
		return true
	}
	if !strings.HasPrefix(live, stored) {
		return false
	}
	rest := live[len(stored):]
	if rest == "" {
		return true
	}
	// A newline ends the command, so `stored + "\n" + anything` is a second
	// command wearing the grant. Refuse multi-line calls outright.
	if strings.ContainsAny(rest, "\n\r") {
		return false
	}
	if !shellBoundary(rest[0]) {
		return false
	}
	return scopeTailAllowed(rest)
}

// shellBoundary reports whether c can follow a granted command without fusing
// it into a different word (`git commit` must not cover `git commitment`).
func shellBoundary(c byte) bool {
	switch c {
	case ' ', '\t', ';', '&', '|', '>', '<', ')':
		return true
	default:
		return false
	}
}

// scopeTailAllowed reports whether everything after the granted prefix stays
// inside the action the operator approved: the command's own arguments, then a
// pipe into read-only filters. Any separator, substitution or write is refused.
func scopeTailAllowed(rest string) bool {
	if strings.Contains(rest, "`") || strings.Contains(rest, "$(") {
		return false
	}
	parts := splitUnquoted(rest, '|')
	if !scopeHeadSafe(parts[0]) {
		return false
	}
	for _, segment := range parts[1:] {
		if !readOnlyFilter(segment) {
			return false
		}
	}
	return true
}

// scopeHeadSafe refuses a separator or a write between the granted prefix and
// the first pipe. `2>&1` and `>/dev/null` are output redirections, not writes to
// a file the caller chose.
func scopeHeadSafe(head string) bool {
	if strings.Contains(head, "&&") || strings.Contains(head, "||") {
		return false
	}
	// ANSI-C quoting is not parsed here; a `$'\''` in the head can leave a
	// real pipe inside a segment the splitter reads as quoted.
	if strings.Contains(head, "$'") || strings.Contains(head, `$"`) {
		return false
	}
	// A pipe must never survive in the head: the splitter and the shell
	// disagreeing on a quote boundary would otherwise release `… | grep "…"
	// | rm …` as a single granted command.
	if len(splitUnquoted(head, '|')) != 1 {
		return false
	}
	for i := 0; i < len(head); i++ {
		switch head[i] {
		case ';', '&', '<':
			// `&` only ever arrives here outside an accepted `>&N` duplication;
			// `<` is a here-string or process substitution, both executable.
			return false
		case '>':
			switch {
			case strings.HasPrefix(head[i:], ">&1"),
				strings.HasPrefix(head[i:], ">&2"),
				strings.HasPrefix(head[i:], ">&-"):
				i += 2
				// `2>&1rm` is a redirect to a FILE named `1rm`, not a
				// duplication: the byte after the fd must end the redirect.
				if i+1 < len(head) && !shellBoundary(head[i+1]) {
					return false
				}
			case strings.HasPrefix(head[i:], ">/dev/null"):
				i += len(">/dev/null") - 1
				if i+1 < len(head) && !shellBoundary(head[i+1]) {
					// `/dev/nullx` is a file, not the null device.
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// readOnlyFilter reports whether one pipe segment is a filter a scope tail may
// use. The set is deliberately tiny and each filter has ONE accepted form, so
// there is no flag grammar to bypass — GNU long-option abbreviations, bundled
// short options and attached operands all have nowhere to hide.
func readOnlyFilter(segment string) bool {
	if strings.ContainsAny(segment, "`;<>&") || strings.Contains(segment, "$(") ||
		strings.Contains(segment, "$'") {
		return false
	}
	if len(splitUnquoted(segment, '|')) != 1 {
		return false
	}
	fields := shellFields(segment)
	if len(fields) == 0 {
		return false
	}
	if strings.Contains(fields[0], "/") || !readOnlyFilters[fields[0]] {
		return false
	}
	return filterArgsAllowed(fields[0], fields[1:])
}

// readOnlyFilters is the allowlist of filters a tail may pipe into.
var readOnlyFilters = map[string]bool{
	"grep": true, "head": true, "tail": true, "sed": true,
}

// filterArgsAllowed accepts exactly one documented form per filter.
func filterArgsAllowed(name string, args []string) bool {
	switch name {
	case "head", "tail":
		return len(args) == 0 || (len(args) == 2 && args[0] == "-n" && digitsOnly(args[1]))
	case "grep":
		if len(args) == 2 && args[0] == "-E" {
			return patternToken(args[1])
		}
		return len(args) == 1 && patternToken(args[0])
	case "sed":
		if len(args) != 2 || args[0] != "-n" {
			return false
		}
		return sedPrintScript.MatchString(strings.Trim(args[1], `'"`))
	default:
		return false
	}
}

// digitsOnly reports whether s is a non-empty decimal number.
func digitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// patternToken reports whether tok is a single non-flag pattern operand.
func patternToken(tok string) bool {
	if tok == "" {
		return false
	}
	// Scan quote-aware: a token may be PARTLY quoted, so `'/etc/'*` is one
	// word whose trailing `*` is unquoted and glob-expands. Only characters
	// outside quotes are checked for expansion, and the dash is checked on the
	// inner text because grep parses `"-f/etc/passwd"` as an option.
	var quote byte
	var inner strings.Builder
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if quote != 0 {
			if quote == '"' && c == '\\' && i+1 < len(tok) {
				i++
				inner.WriteByte(tok[i])
				continue
			}
			if quote == '"' && c == '$' {
				// `$` expands inside double quotes.
				return false
			}
			if c == quote {
				quote = 0
				continue
			}
			inner.WriteByte(c)
			continue
		}
		switch c {
		case '\\':
			// A backslash escapes the next byte, so `\-f` is a literal `-f`
			// to grep: append the escaped byte and skip the expansion check.
			if i+1 < len(tok) {
				i++
				inner.WriteByte(tok[i])
			}
		case '\'', '"':
			quote = c
		default:
			if strings.ContainsRune("*?[]{}~$`", rune(c)) {
				return false
			}
			inner.WriteByte(c)
		}
	}
	if quote != 0 {
		return false
	}
	return !strings.HasPrefix(inner.String(), "-")
}

// sedPrintScript is the only sed program a read-only tail may run: a range
// followed by `p` (`1,80p`, `$p`).
var sedPrintScript = regexp.MustCompile(`^[0-9,$;]*p$`)

// balancedQuotes reports whether s closes every quote it opens, so the text
// after it can be parsed from a clean state.
func balancedQuotes(s string) bool {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\\':
			i++
		case '\'', '"':
			quote = c
		}
	}
	return quote == 0
}

// shellFields splits on whitespace outside quotes, so a quoted pattern with a
// space stays one operand.
func shellFields(s string) []string {
	raw := splitUnquoted(strings.TrimSpace(s), ' ')
	fields := make([]string, 0, len(raw))
	for _, field := range raw {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			fields = append(fields, trimmed)
		}
	}
	return fields
}

// splitUnquoted splits s on sep outside single and double quotes, so a regex
// alternation inside `grep -E "a|b"` is not mistaken for a pipe.
func splitUnquoted(s string, sep byte) []string {
	segments := make([]string, 0, 2)
	var current strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			current.WriteByte(c)
			// Inside double quotes bash lets a backslash escape the next
			// byte; closing the quote early there leaves a real pipe in the
			// head segment and releases an ungranted command.
			if quote == '"' && c == '\\' && i+1 < len(s) {
				i++
				current.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			current.WriteByte(c)
		case '\\':
			current.WriteByte(c)
			if i+1 < len(s) {
				i++
				current.WriteByte(s[i])
			}
		case sep:
			segments = append(segments, current.String())
			current.Reset()
		default:
			current.WriteByte(c)
		}
	}
	return append(segments, current.String())
}

// canonicalJSON re-encodes a JSON document through `any`, which sorts object
// keys and drops insignificant whitespace.
func canonicalJSON(text string) (string, error) {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// standingGrantAllows reports the grant that releases this call, or false.
//
// ⚠️ The live tier is re-classified HERE, through `permission-tier.py`, AFTER
// the store read. A store file is a local fact anything can write, so the file
// alone never releases an operator-only action: an operator-tier verdict
// refuses, and an unwired guard refuses too because Refusal fails closed.
func standingGrantAllows(
	ctx context.Context,
	reader StandingGrantReader,
	guard PermissionTierGuard,
	question Question,
) (*StandingGrant, bool) {
	if reader == nil {
		return nil, false
	}
	grant, ok := reader.Match(ctx, question)
	if !ok {
		return nil, false
	}
	// ⚠️ The recorder is dropped on THIS path deliberately. A standing grant is
	// re-classified at the park site, where no manager has been asked anything — writing
	// a refusal record here would make the timeout denial tell the worker "your manager
	// was refused" when no manager was ever involved, and because a refusal outranks the
	// wake line it would also mask a `send-failed` / `no-manager` wake. Only the answer
	// path (RefuseSettledAnswer) records a refusal.
	guard.Recorder = nil
	if guard.Refusal(ctx, &question, "") != "" {
		return nil, false
	}
	return grant, true
}

// releaseStandingGrant answers a park with a stored grant and records it.
//
// ⚠️ The answer lands BEFORE the record, for the same reason applyPolicy orders
// them that way: a `decided_by: standing-grant` row means the grant released
// this park, and writing it first would record a delivery that never happened.
func (s *supervisor) releaseStandingGrant(
	ctx context.Context,
	id string,
	c *child,
	question Question,
	grant *StandingGrant,
) bool {
	kind := question.Kind
	if kind == "" {
		kind = AnswerKindPermission
	}
	if err := s.Answer(ctx, id, question.RequestID, Answer{
		Kind:     kind,
		Behavior: string(ActionAllow),
	}); err != nil {
		log.Printf(
			"WARNING: standing grant for %s could not be delivered: %v",
			question.RequestID, err,
		)
		return false
	}
	s.policy.Decider.RecordStandingGrant(ctx, id, c.policy, question, grant)
	card := ""
	if grant != nil {
		card = grant.CardID
	}
	log.Printf("standing-grant allow %s for %s (card %s)", question.ToolName, id, card)
	return true
}

// BashScopeMatches reports whether live is inside the Bash command scope stored approved.
//
// It is the exported half of bashScopeMatches, shared with the `standing-permission` CLI so
// the CLI and the park site cannot disagree on which commands a grant releases.
func BashScopeMatches(stored string, live string) bool {
	return bashScopeMatches(stored, live)
}

// StandingPermissionKeyValid reports whether key is a key shape the store's writer produces:
// one lowercase path segment, no traversal.
func StandingPermissionKeyValid(key string) bool {
	return standingGrantKeyPattern.MatchString(key)
}
