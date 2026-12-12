// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package gateanswercheck is the Go port of `scripts/gate-answer-check.py` — the mechanical
// half of `agents/gate-answerer.md`: may THIS manager answer this gate card, and if so what
// is it asking.
//
// Slice (a) lands the parts that need no judgment: the identity check, the two expect
// hashes, the dedup ledger, the CLI contract and the `--release` arm. The verdict itself is
// behind the Decider interface, which the later slices fill in — a port that stubbed a
// verdict would be worse than no port, because `answerable` is what releases a worker's
// park.
//
// ⚠️ **Fail closed, every branch.** An unreadable input refuses rather than passes: an
// answer this session cannot justify is the act the answerer exists never to take.
package gateanswercheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Verdict values, the Python's own.
const (
	// Answerable means every mechanical gate passed.
	Answerable = "answerable"
	// Escalate means leave the card for the operator.
	Escalate = "escalate"
	// Skip means there is nothing to answer.
	Skip = "skip"
)

// DefaultAnsweredBy is the provenance the store records when the caller names none.
const DefaultAnsweredBy = "supervisor:gate-answerer"

// LedgerTTLSeconds bounds how long a booked card stays booked.
const LedgerTTLSeconds = 7 * 24 * 3600

// uuidRe is the session-id shape, and the ledger's own key guard: a path is never built
// from a value that is not a UUID.
var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// isTierChoice is argparse's `choices=` for `--max-tier`.
func isTierChoice(value string) bool {
	_, ok := tierRank[value]
	return ok
}

// tierRank orders the tiers, an unknown one ranking top (the strictest).
var tierRank = map[string]int{"allowlist": 0, "manager": 1, "operator": 2}

// stateRoot is the one tree the environment overrides may name.
func stateRoot() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "state")
}

// LedgerDir is where the per-manager dedup ledgers live.
//
// ⚠️ The override is CONFINED to `~/.claude/state`, which is the Python's `confined()`.
// Both paths this package reads or writes come from the environment of the process the
// model runs, so an unconfined override is a write anywhere the user can write — a ledger
// pointed at `~/.claude` overwrites `settings.json`. An override that resolves outside the
// tree is ignored in favour of the default, never honoured with a warning.
func LedgerDir() string {
	root := stateRoot()
	return confined("SUPERVISOR_GATE_ANSWER_DIR", filepath.Join(root, "gate-answer"), root)
}

// confined is the Python's `confined(env_name, default)`: an env override, honoured only
// when it resolves under `root` — else the default.
func confined(envName, fallback, root string) string {
	value := os.Getenv(envName)
	if value == "" {
		return fallback
	}
	real := realPath(expandUser(value))
	if real == root || strings.HasPrefix(real, root+string(os.PathSeparator)) {
		return real
	}
	return fallback
}

// expandUser resolves a leading `~`, as `os.path.expanduser` did.
func expandUser(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~"))
}

// realPath resolves symlinks where they exist and keeps the lexical path where they do
// not — Python's `os.path.realpath` is non-strict, so a path that does not exist yet still
// resolves. `filepath.EvalSymlinks` alone would error and fall back to the default, which
// would silently move a first run off the directory it named.
func realPath(path string) string {
	cleaned := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	parent := filepath.Dir(cleaned)
	if parent == cleaned {
		return cleaned
	}
	return filepath.Join(realPath(parent), filepath.Base(cleaned))
}

// LedgerPath is one manager's ledger. A session id that is not a UUID is refused, so the
// path can never be built from an argument.
func LedgerPath(selfID, root string) (string, error) {
	if !uuidRe.MatchString(selfID) {
		return "", fmt.Errorf("ledger key is not a session id: %q", selfID)
	}
	dir := root
	if dir == "" {
		dir = LedgerDir()
	}
	return filepath.Join(dir, selfID+".json"), nil
}

// ResolveSelf is `(session id, refusal)`: the environment's session id when `--self`
// matches it, else a refusal.
//
// ⚠️ **Identity is not an argument.** The environment's value is what ownership is checked
// against — a caller that passed another manager's id would otherwise answer that
// manager's workers. A missing variable refuses.
func ResolveSelf(argSelf string, environ map[string]string) (string, string) {
	env := environ["CLAUDE_CODE_SESSION_ID"]
	if env == "" {
		return "", "CLAUDE_CODE_SESSION_ID is unset, so this session cannot prove who it is"
	}
	if !uuidRe.MatchString(env) {
		return "", "CLAUDE_CODE_SESSION_ID is not a session id"
	}
	if argSelf != env {
		return "", "--self does not match CLAUDE_CODE_SESSION_ID; ownership is never taken from an argument"
	}
	return env, ""
}

// QuestionHash is what `--expect` must match: the parked call's request id, tool and full
// input.
func QuestionHash(question map[string]any) string {
	return sha256Hex(pythonDumps(map[string]any{
		"request_id": question["request_id"],
		"tool":       question["tool_name"],
		"input":      question["input"],
	}))
}

// PickHash is what `--expect` must match for a pick card: the item id, its payload and its
// options.
func PickHash(item map[string]any) string {
	return sha256Hex(pythonDumps(map[string]any{
		"item_id": item["item_id"],
		"payload": item["payload"],
		"options": item["options"],
	}))
}

// pythonDumps renders a value the way `json.dumps(value, sort_keys=True)` did, because the
// hash is over those exact bytes: sorted keys, `", "` between members and `": "` after each
// key. A Go `json.Marshal` drops the spaces and every expect hash would miss.
func pythonDumps(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		encoded, _ := json.Marshal(typed)
		// Go's encoder escapes `<`, `>` and `&` for HTML safety; `json.dumps` does not, and
		// the hash is over those exact bytes. Undo the three, then apply the one escape
		// Python does make: non-ASCII as `\uXXXX` (`ensure_ascii=True`).
		text := unescapeHTML(string(encoded))
		return ensureASCII(text)
	case json.Number:
		// Decoded with UseNumber, so an integer stays an integer: `json.dumps(5)` is `5`,
		// while a float64 would print `5` here and `5.0` in Python.
		return string(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return pythonFloat(typed)
	case int:
		return strconv.Itoa(typed)
	case int32:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, pythonDumps(key)+": "+pythonDumps(typed[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]string:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, pythonDumps(key)+": "+pythonDumps(typed[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		parts := make([]string, 0, len(typed))
		for _, entry := range typed {
			parts = append(parts, pythonDumps(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []string:
		parts := make([]string, 0, len(typed))
		for _, entry := range typed {
			parts = append(parts, pythonDumps(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		// A shape this encoder does not enumerate — a struct, a named type, a pointer. The
		// bytes are Go's rather than Python's, so a caller hashing one of those is already on
		// its own; the two escaping passes still apply, so at least `<`, `>` and `&` are not
		// written as `<` where Python writes them raw.
		encoded, _ := json.Marshal(typed)
		return ensureASCII(unescapeHTML(string(encoded)))
	}
}

// pythonFloat renders a float the way `json.dumps` does: Python's `repr`, which is the
// shortest round-tripping digit string placed at PYTHON's fixed/exponent threshold.
//
// ⚠️ Go's `'g'` verb uses a different threshold — it goes exponential at an exponent of 6,
// where Python stays fixed up to a decimal point at position 16 — so `1234567.0` would
// print `1.234567e+06` against Python's `1234567.0`, and every `--expect` hash over a
// payload carrying such a number would miss.
func pythonFloat(value float64) string {
	negative := math.Signbit(value)
	absolute := math.Abs(value)
	if math.IsNaN(absolute) {
		return "NaN"
	}
	if math.IsInf(absolute, 0) {
		if negative {
			return "-Infinity"
		}
		return "Infinity"
	}
	// `'e'` with -1 precision yields the shortest round-tripping digits AND the decimal
	// exponent, which is what the fixed/exponent choice below is made from.
	scientific := strconv.FormatFloat(absolute, 'e', -1, 64)
	mantissa, exponentText, _ := strings.Cut(scientific, "e")
	exponent, _ := strconv.Atoi(exponentText)
	digits := strings.Replace(mantissa, ".", "", 1)
	// decpt is how many digits sit before the decimal point, Python's `_Py_dg_dtoa` decpt.
	decpt := exponent + 1

	var out string
	switch {
	case decpt <= -4 || decpt > 16:
		out = digits[:1]
		if len(digits) > 1 {
			out += "." + digits[1:]
		}
		sign, magnitude := "+", exponent
		if magnitude < 0 {
			sign, magnitude = "-", -magnitude
		}
		out += fmt.Sprintf("e%s%02d", sign, magnitude)
	case decpt <= 0:
		out = "0." + strings.Repeat("0", -decpt) + digits
	case decpt >= len(digits):
		out = digits + strings.Repeat("0", decpt-len(digits)) + ".0"
	default:
		out = digits[:decpt] + "." + digits[decpt:]
	}
	if negative {
		return "-" + out
	}
	return out
}

// unescapeHTML undoes the three HTML escapes Go's encoder adds, without touching a literal
// `\u003c` the caller wrote: an escaped backslash (`\\u003c`) is left alone, which a blind
// string replace would corrupt.
func unescapeHTML(quoted string) string {
	var builder strings.Builder
	for i := 0; i < len(quoted); i++ {
		// An escaped backslash is two bytes and is copied whole: consuming the second as the
		// start of an HTML escape would turn the literal text `\u003c` into `<`.
		if quoted[i] == '\\' && i+1 < len(quoted) && quoted[i+1] == '\\' {
			builder.WriteString(`\\`)
			i++
			continue
		}
		if quoted[i] == '\\' && i+1 < len(quoted) && quoted[i+1] == 'u' && i+5 < len(quoted) {
			switch quoted[i+2 : i+6] {
			case "003c":
				builder.WriteByte('<')
				i += 5
				continue
			case "003e":
				builder.WriteByte('>')
				i += 5
				continue
			case "0026":
				builder.WriteByte('&')
				i += 5
				continue
			}
		}
		builder.WriteByte(quoted[i])
	}
	return builder.String()
}

// ensureASCII rewrites every non-ASCII rune in an already-quoted JSON string as the
// `\uXXXX` escape `json.dumps` emits by default.
func ensureASCII(quoted string) string {
	var builder strings.Builder
	for _, r := range quoted {
		if r < 0x80 {
			builder.WriteRune(r)
			continue
		}
		if r <= 0xFFFF {
			builder.WriteString(fmt.Sprintf(`\u%04x`, r))
			continue
		}
		// Above the BMP Python emits a surrogate pair.
		value := r - 0x10000
		builder.WriteString(fmt.Sprintf(`\u%04x\u%04x`, 0xD800+(value>>10), 0xDC00+(value&0x3FF)))
	}
	return builder.String()
}

// sha256Hex is the hash every expect value is built from.
func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// ParseTS parses a timezone-aware stamp, or reports false for a missing or unparsable one.
func ParseTS(value any) (time.Time, bool) {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// Stricter returns the more restrictive of two tier readings; an unknown tier ranks top.
func Stricter(a, b map[string]any) map[string]any {
	rank := func(m map[string]any) int {
		tier, _ := m["tier"].(string)
		if r, ok := tierRank[tier]; ok {
			return r
		}
		return 3
	}
	if rank(a) >= rank(b) {
		return a
	}
	return b
}

// Entry is one ledger record.
type Entry struct {
	State   string  `json:"state,omitempty"`
	Verdict string  `json:"verdict,omitempty"`
	Expect  string  `json:"expect,omitempty"`
	Why     string  `json:"why,omitempty"`
	RC      *int    `json:"rc,omitempty"`
	At      float64 `json:"at"`
}

// Ledger is this manager's dedup ledger. `Items == nil` is the unreadable-ledger state:
// every item then reads as already handled, so nothing is judged twice — the run answers
// nothing instead of answering twice.
type Ledger struct {
	Path  string
	Items map[string]Entry
	lock  *os.File
	Now   func() time.Time
}

// OpenLedger reads the ledger under an exclusive lock. The lock spans read → decide → write,
// so two answerers dispatched for the same item cannot both find it unseen.
func OpenLedger(path string) (*Ledger, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create ledger dir: %w", err)
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_APPEND, 0o600) // #nosec G304 -- a UUID-keyed path.
	if err != nil {
		return nil, fmt.Errorf("open ledger lock: %w", err)
	}
	if lockErr := flockExclusive(lock); lockErr != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("lock ledger: %w", lockErr)
	}
	ledger := &Ledger{Path: path, Items: map[string]Entry{}, lock: lock, Now: time.Now}
	data, readErr := os.ReadFile(path) // #nosec G304 -- a UUID-keyed path.
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return ledger, nil
		}
		// An unreadable ledger is not an empty one.
		ledger.Items = nil
		return ledger, nil
	}
	var stored struct {
		Items map[string]Entry `json:"items"`
	}
	if unmarshalErr := json.Unmarshal(data, &stored); unmarshalErr != nil || stored.Items == nil {
		ledger.Items = nil
		return ledger, nil
	}
	ledger.Items = stored.Items
	return ledger, nil
}

// Record books an item. An unreadable ledger records nothing.
func (l *Ledger) Record(itemID string, entry Entry) {
	if l.Items == nil {
		return
	}
	entry.At = float64(l.Now().Unix())
	l.Items[itemID] = entry
}

// Forget drops one entry, returning the card to every other answerer. A booked card is
// `skip` for this manager's lifetime, so releasing is the only repair for a path that books
// a card and then fails to answer it.
func (l *Ledger) Forget(itemID string) {
	if l.Items == nil {
		return
	}
	delete(l.Items, itemID)
}

// Save writes the ledger atomically, dropping entries past the TTL.
func (l *Ledger) Save() error {
	if l.Items == nil {
		return nil
	}
	cutoff := float64(l.Now().Unix() - LedgerTTLSeconds)
	kept := map[string]Entry{}
	for key, entry := range l.Items {
		if entry.At >= cutoff {
			kept[key] = entry
		}
	}
	payload, err := json.Marshal(map[string]any{"items": kept})
	if err != nil {
		return fmt.Errorf("marshal ledger: %w", err)
	}
	tmp := fmt.Sprintf("%s.%d.tmp", l.Path, os.Getpid())
	if writeErr := os.WriteFile(tmp, payload, 0o600); writeErr != nil {
		return fmt.Errorf("write ledger: %w", writeErr)
	}
	if renameErr := os.Rename(tmp, l.Path); renameErr != nil {
		return fmt.Errorf("rename ledger: %w", renameErr)
	}
	return nil
}

// Close saves and releases the lock. It is idempotent, so a caller may close explicitly to
// report a save failure and still leave the deferred close as a safety net.
func (l *Ledger) Close() error {
	if l.lock == nil {
		return nil
	}
	saveErr := l.Save()
	_ = flockUnlock(l.lock)
	_ = l.lock.Close()
	l.lock = nil
	return saveErr
}

// Decider is the verdict the later slices fill in. Slice (a) carries the interface so the
// CLI, the ledger and the release arm can be exercised without a stubbed `answerable`.
type Decider interface {
	// Decide returns one verdict for one item.
	Decide(ctx context.Context, itemID string, answering bool, expect string) (map[string]any, error)
}

// Config is the environment one run executes against.
type Config struct {
	// SelfID is the resolved session id.
	SelfID string
	// LedgerRoot overrides the ledger directory.
	LedgerRoot string
	// Environ is the process environment, injected so a test controls the session id.
	Environ map[string]string
	// Decider produces the verdict for one item.
	Decider Decider
}

// Exit codes, the Python's own.
const (
	// ExitOK is a run that produced every verdict.
	ExitOK = 0
	// ExitRefused is a refused identity.
	ExitRefused = 2
	// ExitNotAnswered is `--answer` on a card the check would not answer.
	ExitNotAnswered = 4
)

// Run executes one invocation. argv is the argument list after the subcommand name.
func Run(ctx context.Context, cfg Config, argv []string, out, errOut io.Writer) int {
	// argparse answers `-h`/`--help` on stdout with exit 0 before any validation, so a
	// manager asking what the flags are never gets a refusal.
	for _, arg := range argv {
		if arg == "-h" || arg == "--help" {
			_, _ = fmt.Fprint(out, helpText)
			return ExitOK
		}
	}
	opts, err := parseArgs(argv)
	if err != "" {
		writeUsageError(errOut, err)
		return ExitRefused
	}
	selfID, refusal := ResolveSelf(opts.selfID, cfg.Environ)
	if refusal != "" {
		_, _ = fmt.Fprintf(out, "REFUSED: %s\n", refusal)
		return ExitRefused
	}
	// A missing Decider is a wiring bug, and it must read as one: dereferencing a nil
	// interface panics, which would take the whole run down instead of reporting which call
	// was misconfigured.
	if cfg.Decider == nil {
		_, _ = fmt.Fprintln(out, "REFUSED: no decider is wired, so no item can be judged")
		return ExitRefused
	}
	path, pathErr := LedgerPath(selfID, cfg.LedgerRoot)
	if pathErr != nil {
		_, _ = fmt.Fprintf(out, "REFUSED: %v\n", pathErr)
		return ExitRefused
	}
	ledger, ledgerErr := OpenLedger(path)
	if ledgerErr != nil {
		_, _ = fmt.Fprintf(out, "REFUSED: %v\n", ledgerErr)
		return ExitRefused
	}
	defer func() { _ = ledger.Close() }()

	if opts.release {
		itemID := stripHST(opts.items[0])
		ledger.Forget(itemID)
		// ⚠️ The save is CHECKED here, not left to the deferred Close. The Python's
		// `with Ledger(...)` saves on exit and an OSError propagates out of the block, so a
		// release whose write did not land is never reported as success — and the deferred
		// close cannot report anything at all, because `return` has already happened.
		if closeErr := ledger.Close(); closeErr != nil {
			_, _ = fmt.Fprintf(out, "REFUSED: %v\n", closeErr)
			return ExitRefused
		}
		_, _ = fmt.Fprintln(out, mustJSON(map[string]any{"item_id": itemID, "released": true}))
		return ExitOK
	}

	for _, raw := range opts.items {
		itemID := stripHST(raw)
		// The dedup ledger is consulted BEFORE the verdict: a booked card is `skip` for this
		// manager's lifetime, which is what stops two answerers settling one park.
		//
		// ⚠️ An UNREADABLE ledger books everything. `Items == nil` is that state, and reading
		// it as "nothing booked" would answer a card the ledger might already hold — the
		// fail-open the lock exists to prevent. The Python's `_AllSeen` view does the same.
		//
		// ⚠️ **`--answer` is gated on the ledger too, and that is the same fail-closed half.**
		// The Python refuses to answer unless this manager already booked the card
		// `checked`/`answerable`; without that gate an `--answer` run settles a card nothing
		// judged, and an unreadable ledger (which holds no entry at all) would read as
		// "nothing booked" and do exactly that. Both print the skip verdict and exit 4 — the
		// Python's own NOT_ANSWERED arm, not a silent continue.
		if opts.answer {
			entry, booked := ledger.Items[itemID]
			if !booked || entry.State != "checked" || entry.Verdict != Answerable {
				state := "no entry"
				switch {
				case ledger.Items == nil:
					state = "ledger-unreadable"
				case booked && entry.State != "":
					state = entry.State
				}
				why := "not checked answerable by this manager first (ledger: " + state + ")"
				_, _ = fmt.Fprintln(out, mustJSON(map[string]any{
					"item_id": itemID, "verdict": Skip, "why": why, "state": state,
				}))
				_, _ = fmt.Fprintf(out, "NOT_ANSWERED: re-check reads %v — %v\n", Skip, why)
				return ExitNotAnswered
			}
		} else if ledger.Items == nil {
			_, _ = fmt.Fprintln(out, mustJSON(map[string]any{
				"item_id": itemID, "verdict": Skip,
				"why": "the dedup ledger is unreadable, so nothing can be proven unbooked",
			}))
			continue
		} else if entry, booked := ledger.Items[itemID]; booked {
			_, _ = fmt.Fprintln(out, mustJSON(map[string]any{
				"item_id": itemID, "verdict": Skip, "why": "already checked by this manager",
				"state": entry.State,
			}))
			continue
		}
		verdict, decideErr := cfg.Decider.Decide(ctx, itemID, opts.answer, opts.expect)
		if decideErr != nil {
			_, _ = fmt.Fprintf(out, "REFUSED: %v\n", decideErr)
			return ExitRefused
		}
		_, _ = fmt.Fprintln(out, mustJSON(verdict))
		if opts.answer {
			if verdict["verdict"] != Answerable {
				_, _ = fmt.Fprintf(out, "NOT_ANSWERED: re-check reads %v — %v\n", verdict["verdict"], verdict["why"])
				return ExitNotAnswered
			}
			// The later slice answers here; slice (a) refuses rather than pretending.
			_, _ = fmt.Fprintln(out, "NOT_ANSWERED: the answer arm is not ported yet")
			return ExitNotAnswered
		}
		if !opts.dry {
			state, _ := verdict["verdict"].(string)
			if state == Answerable || state == Escalate {
				expect, _ := verdict["expect"].(string)
				why, _ := verdict["why"].(string)
				ledger.Record(itemID, Entry{State: "checked", Verdict: state, Expect: expect, Why: why})
			}
		}
	}
	// Reported, not swallowed: a ledger that could not be written re-opens the double-answer
	// the lock exists to prevent, so the run is refused rather than read as success.
	if err := ledger.Close(); err != nil {
		_, _ = fmt.Fprintf(out, "REFUSED: %v\n", err)
		return ExitRefused
	}
	return ExitOK
}

// options is the parsed argument set.
type options struct {
	selfID  string
	items   []string
	answer  bool
	expect  string
	dry     bool
	by      string
	maxTier string
	release bool
}

// parseArgs reads the Python's flag set and its four usage refusals.
func parseArgs(argv []string) (options, string) {
	opts := options{by: DefaultAnsweredBy, maxTier: "operator"}
	argv = expandEquals(argv)
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--self":
			if i+1 >= len(argv) {
				return opts, "--self needs a value"
			}
			opts.selfID = argv[i+1]
			i++
		case "--item":
			if i+1 >= len(argv) {
				return opts, "--item needs a value"
			}
			opts.items = append(opts.items, argv[i+1])
			i++
		case "--expect":
			if i+1 >= len(argv) {
				return opts, "--expect needs a value"
			}
			opts.expect = argv[i+1]
			i++
		case "--by":
			if i+1 >= len(argv) {
				return opts, "--by needs a value"
			}
			opts.by = argv[i+1]
			i++
		case "--max-tier":
			if i+1 >= len(argv) {
				return opts, "--max-tier needs a value"
			}
			// argparse's `choices=` refuses an unknown tier, and that refusal is load-bearing
			// rather than tidy: `Stricter` ranks an unrecognised tier top, so a typo would
			// silently narrow this manager to answering nothing instead of saying so.
			if !isTierChoice(argv[i+1]) {
				return opts, fmt.Sprintf(
					"argument --max-tier: invalid choice: '%s' (choose from 'allowlist', 'manager', 'operator')",
					argv[i+1],
				)
			}
			opts.maxTier = argv[i+1]
			i++
		case "--answer":
			opts.answer = true
		case "--dry":
			opts.dry = true
		case "--release":
			opts.release = true
		default:
			return opts, fmt.Sprintf("unrecognized argument %s", strconv.Quote(argv[i]))
		}
	}
	if !strings.HasPrefix(opts.by, "supervisor:") {
		return opts, "--by must start with 'supervisor:' — a manager never answers in the operator's name"
	}
	if opts.release && len(opts.items) != 1 {
		return opts, "--release takes exactly one --item"
	}
	if opts.selfID == "" || len(opts.items) == 0 {
		return opts, "pass --self <this session id> and at least one --item"
	}
	if opts.answer && (len(opts.items) != 1 || opts.expect == "") {
		return opts, "--answer takes exactly one --item and its --expect hash"
	}
	return opts, ""
}

// usageText is argparse's own usage block for this script, byte for byte — a caller that
// greps the refusal reads the same two lines whether the Python or the Go answered.
const usageText = "usage: gate-answer-check.py [-h] [--self SELF_ID] [--item ITEM] [--answer]\n" +
	"                            [--expect EXPECT] [--dry] [--by BY]\n" +
	"                            [--max-tier {allowlist,manager,operator}]\n" +
	"                            [--release]\n"

// helpText is argparse's `-h` body, byte for byte — the usage block, the description and the
// option table. It goes to STDOUT with exit 0, where a refusal goes to stderr with exit 2;
// a manager that types `-h` is asking, not mis-invoking.
const helpText = usageText +
	"\nMay THIS manager answer this gate card — and if so, what is it asking?\n" +
	"\noptions:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --self SELF_ID\n" +
	"  --item ITEM\n" +
	"  --answer              re-check ONE item and, only when answerable, answer it\n" +
	"  --expect EXPECT       with --answer: the `expect` hash the check printed\n" +
	"  --dry                 classify WITHOUT recording a ledger entry — the pre-\n" +
	"                        answer probe\n" +
	"  --by BY               with --answer: the provenance the store records (must\n" +
	"                        be supervisor:*)\n" +
	"  --max-tier {allowlist,manager,operator}\n" +
	"                        refuse (without booking) any card above this tier — a\n" +
	"                        caller that may only settle the mechanical tier passes\n" +
	"                        `allowlist`\n" +
	"  --release             drop this item's ledger entry, returning the card to\n" +
	"                        other answerers\n"

// writeUsageError prints the refusal the way argparse did: the usage block, then
// `<prog>: error: <message>` on stderr, exit 2.
func writeUsageError(errOut io.Writer, message string) {
	_, _ = fmt.Fprint(errOut, usageText)
	_, _ = fmt.Fprintf(errOut, "gate-answer-check.py: error: %s\n", message)
}

// expandEquals rewrites `--flag=value` into two tokens, which argparse accepts for every
// option that takes a value. Without it a caller using the equals form is refused as an
// unknown flag — a refusal the Python never made.
func expandEquals(argv []string) []string {
	expanded := make([]string, 0, len(argv))
	for _, arg := range argv {
		if strings.HasPrefix(arg, "--") {
			if flag, value, found := strings.Cut(arg, "="); found {
				expanded = append(expanded, flag, value)
				continue
			}
		}
		expanded = append(expanded, arg)
	}
	return expanded
}

// stripHST drops the feed's `hst:` prefix.
func stripHST(itemID string) string {
	return strings.TrimPrefix(strings.TrimSpace(itemID), "hst:")
}

// mustJSON renders one verdict line.
func mustJSON(value map[string]any) string {
	data, _ := json.Marshal(value)
	return string(data)
}
