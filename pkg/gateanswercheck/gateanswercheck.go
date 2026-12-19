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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"reflect"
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

// tierRank orders the tiers, an unknown one ranking top (the strictest).
var tierRank = map[string]int{"allowlist": 0, "manager": 1, "operator": 2}

// LedgerDir is where the per-manager dedup ledgers live.
//
// ⚠️ `SUPERVISOR_GATE_ANSWER_DIR` is honoured **only when it resolves under `~/.claude/state`**,
// else the default stands — the Python's `confined()`. Both paths this package reads and
// writes come from the process environment, so an unconfined override is a write anywhere the
// user can write: a ledger pointed at `~/.claude` would overwrite `settings.json`.
func LedgerDir() string {
	home := mustHomeDir()
	xdg := os.Getenv("XDG_STATE_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".local", "state")
	}
	defaultDir := filepath.Join(xdg, "claude-supervisor", "gate-answer")
	value := os.Getenv("SUPERVISOR_GATE_ANSWER_DIR")
	if value == "" {
		return defaultDir
	}
	expanded := expandHome(value, home)
	resolved, ok := resolveRealStrict(expanded)
	if !ok {
		return defaultDir
	}
	real := filepath.Clean(resolved)
	roots := []string{}
	for _, rootPath := range []string{
		filepath.Join(home, ".claude", "state"),
		filepath.Join(xdg, "claude-supervisor"),
	} {
		resolvedRoot, ok := resolveRealStrict(rootPath)
		if !ok {
			return defaultDir
		}
		roots = append(roots, filepath.Clean(resolvedRoot))
	}
	for _, root := range roots {
		if real == root || strings.HasPrefix(real, root+string(os.PathSeparator)) {
			return real
		}
	}
	return defaultDir
}

// unavailableHome is the absolute placeholder used when no home directory can be resolved;
// it is never writable, so ledger operations fail closed instead of landing in the cwd.
const unavailableHome = "/nonexistent-home"

// mustHomeDir is the home directory, falling back to the passwd entry when $HOME is unset
// (Python's expanduser behaviour), and an unwritable absolute placeholder when both fail.
func mustHomeDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	if current, err := user.Current(); err == nil && current.HomeDir != "" {
		return current.HomeDir
	}
	return unavailableHome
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
	if dir == unavailableHome || strings.HasPrefix(dir, unavailableHome+string(filepath.Separator)) {
		return "", fmt.Errorf("home directory unavailable — refusing a relative ledger path")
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
// input. Decode JSON with [DecodeJSON] (or json.Decoder.UseNumber) so integers stay
// json.Number rather than becoming float64 and hashing differently from Python.
func QuestionHash(question map[string]any) string {
	return sha256Hex(pythonDumps(map[string]any{
		"request_id": question["request_id"],
		"tool":       question["tool_name"],
		"input":      question["input"],
	}))
}

// PickHash is what `--expect` must match for a pick card: the item id, its payload and its
// options. Decode JSON with [DecodeJSON] (or json.Decoder.UseNumber) so integers stay
// json.Number rather than becoming float64 and hashing differently from Python.
func PickHash(item map[string]any) string {
	return sha256Hex(pythonDumps(map[string]any{
		"item_id": item["item_id"],
		"payload": item["payload"],
		"options": item["options"],
	}))
}

// DecodeJSON decodes JSON keeping numbers as json.Number, the representation the expect
// hashes require for parity with Python's json.loads (which preserves integers).
func DecodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// pythonDumps renders a value the way `json.dumps(value, sort_keys=True)` did, because the
// hash is over those exact bytes: sorted keys, `", "` between members and `": "` after each
// key. A Go `json.Marshal` drops the spaces and every expect hash would miss.
func pythonDumps(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return pythonQuote(typed)
	case json.Number:
		return pythonNumber(string(typed))
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return pythonFloat(typed)
	case int:
		return strconv.Itoa(typed)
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
	case []any:
		parts := make([]string, 0, len(typed))
		for _, entry := range typed {
			parts = append(parts, pythonDumps(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return pythonDumpsReflect(reflect.ValueOf(typed))
	}
}

func pythonDumpsReflect(value reflect.Value) string {
	if !value.IsValid() {
		return "null"
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Ptr:
		if value.IsNil() {
			return "null"
		}
		return pythonDumps(value.Elem().Interface())
	case reflect.String:
		return pythonQuote(value.String())
	case reflect.Bool:
		if value.Bool() {
			return "true"
		}
		return "false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(value.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(value.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return pythonFloat(value.Float())
	case reflect.Slice, reflect.Array:
		if value.Kind() == reflect.Slice && value.IsNil() {
			return "null"
		}
		parts := make([]string, 0, value.Len())
		for i := 0; i < value.Len(); i++ {
			parts = append(parts, pythonDumpsReflect(value.Index(i)))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case reflect.Map:
		if value.IsNil() {
			return "null"
		}
		if value.Type().Key().Kind() != reflect.String {
			return "null"
		}
		keys := make([]string, 0, value.Len())
		for _, key := range value.MapKeys() {
			keys = append(keys, key.String())
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, pythonQuote(key)+": "+pythonDumpsReflect(value.MapIndex(reflect.ValueOf(key))))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return "null"
	}
}

// pythonQuote renders a string the way Python json.dumps(ensure_ascii=True) does.
func pythonQuote(value string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		default:
			switch {
			case r < 0x20 || r == 0x7f:
				builder.WriteString(fmt.Sprintf(`\u%04x`, r))
			case r < 0x80:
				builder.WriteRune(r)
			case r <= 0xFFFF:
				builder.WriteString(fmt.Sprintf(`\u%04x`, r))
			default:
				value := r - 0x10000
				builder.WriteString(fmt.Sprintf(`\u%04x\u%04x`, 0xD800+(value>>10), 0xDC00+(value&0x3FF)))
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

// pythonNumber canonicalises a JSON number literal the way json.loads + json.dumps does.
func pythonNumber(literal string) string {
	if !strings.ContainsAny(literal, ".eE") {
		if integer, ok := new(big.Int).SetString(literal, 10); ok {
			return integer.String()
		}
		return literal
	}
	value, err := strconv.ParseFloat(literal, 64)
	if err != nil {
		return literal
	}
	return pythonFloat(value)
}

// pythonFloat renders a float like Python's repr.
func pythonFloat(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Infinity"
	case math.IsInf(value, -1):
		return "-Infinity"
	}
	abs := math.Abs(value)
	if abs != 0 && (abs < 1e-4 || abs >= 1e16) {
		text := strconv.FormatFloat(value, 'e', -1, 64)
		return normaliseExponent(text)
	}
	text := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.ContainsAny(text, ".") {
		text += ".0"
	}
	return text
}

func normaliseExponent(text string) string {
	idx := strings.IndexAny(text, "eE")
	if idx < 0 {
		return text
	}
	mantissa, exponent := text[:idx], text[idx+1:]
	sign := "+"
	if len(exponent) > 0 && (exponent[0] == '+' || exponent[0] == '-') {
		sign = string(exponent[0])
		exponent = exponent[1:]
	}
	if len(exponent) < 2 {
		exponent = "0" + exponent
	}
	return mantissa + "e" + sign + exponent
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
	State    string  `json:"state,omitempty"`
	Verdict  string  `json:"verdict,omitempty"`
	Expect   string  `json:"expect,omitempty"`
	Why      string  `json:"why,omitempty"`
	RC       *int    `json:"rc,omitempty"`
	Delivery string  `json:"delivery,omitempty"`
	At       float64 `json:"at"`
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
	if readErr != nil && os.IsNotExist(readErr) && os.Getenv("SUPERVISOR_GATE_ANSWER_DIR") == "" {
		legacy := filepath.Join(mustHomeDir(), ".claude", "state", "gate-answer", filepath.Base(path))
		if info, statErr := os.Stat(legacy); statErr == nil && !info.IsDir() {
			legacyData, legacyErr := os.ReadFile(legacy) // #nosec G304 -- a UUID-keyed path.
			if legacyErr != nil {
				ledger.Items = nil
				return ledger, nil
			}
			data, readErr = legacyData, nil
		}
	}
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
	// RunAnswer executes the answer arm's argv and returns its exit code.
	RunAnswer func(argv []string) int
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
		if ledger.Items == nil {
			_, _ = fmt.Fprintln(out, "REFUSED: the dedup ledger is unreadable")
			return ExitRefused
		}
		itemID := stripHST(opts.items[0])
		ledger.Forget(itemID)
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
		if ledger.Items == nil {
			_, _ = fmt.Fprintln(out, mustJSON(map[string]any{
				"item_id": itemID, "verdict": Skip,
				"why": "the dedup ledger is unreadable, so nothing can be proven unbooked",
			}))
			if opts.answer {
				_, _ = fmt.Fprintln(out, "NOT_ANSWERED: re-check reads skip — the dedup ledger is unreadable")
				return ExitNotAnswered
			}
			continue
		}
		if opts.answer {
			entry, booked := ledger.Items[itemID]
			if !booked || (entry.State != "checked" && entry.State != "failed") || entry.Verdict != Answerable {
				why := "not checked answerable by this manager first (ledger: no entry)"
				if booked {
					why = fmt.Sprintf("not checked answerable by this manager first (ledger: %s)", entry.State)
				}
				_, _ = fmt.Fprintln(out, mustJSON(map[string]any{"item_id": itemID, "verdict": Skip, "why": why}))
				_, _ = fmt.Fprintf(out, "NOT_ANSWERED: re-check reads skip — %s\n", why)
				return ExitNotAnswered
			}
		}
		if entry, booked := ledger.Items[itemID]; booked && !opts.answer {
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
		// `--max-tier` is enforced here as well as inside the verdict's own producer, for the
		// same reason the Python re-reads the tier on the answer call: a caller that may only
		// settle the mechanical tier must not be handed a higher one by a stale decision.
		kind, _ := verdict["kind"].(string)
		tier, _ := verdict["tier"].(string)
		if tier != "" {
			if overrideVerdict, why := TierCeiling(verdict, opts.maxTier); overrideVerdict != "" {
				verdict["verdict"] = overrideVerdict
				verdict["why"] = why
			}
		} else if verdict["verdict"] == Answerable && (kind == "permission" || kind == "approve") {
			verdict["verdict"] = Escalate
			verdict["why"] = "answerable verdict carries no tier — refusing to widen the ceiling"
		}
		_, _ = fmt.Fprintln(out, mustJSON(verdict))
		if opts.answer {
			if verdict["verdict"] != Answerable {
				_, _ = fmt.Fprintf(out, "NOT_ANSWERED: re-check reads %v — %v\n", verdict["verdict"], verdict["why"])
				return ExitNotAnswered
			}
			answerArgv := AnswerArgv(verdict, opts.by)
			if answerArgv == nil {
				_, _ = fmt.Fprintf(out, "NOT_ANSWERED: re-check reads %v — %v\n", verdict["verdict"], verdict["why"])
				return ExitNotAnswered
			}
			expect, _ := verdict["expect"].(string)
			ledger.Record(itemID, Entry{State: "answering", Verdict: Answerable, Expect: expect})
			if saveErr := ledger.Save(); saveErr != nil {
				_, _ = fmt.Fprintf(out, "REFUSED: %v\n", saveErr)
				return ExitRefused
			}
			runAnswer := cfg.RunAnswer
			if runAnswer == nil {
				runAnswer = defaultRunAnswer
			}
			rc := runAnswer(answerArgv)
			state, delivery := LedgerStateForExit(rc)
			ledger.Record(itemID, Entry{State: state, Verdict: Answerable, Expect: expect, RC: &rc, Delivery: delivery})
			if state == "failed" {
				_, _ = fmt.Fprintf(out, "ARM_FAILED: exit %d — the card is still open; the ledger records `failed` so this item stays answerable\n", rc)
			} else if delivery == "unconfirmed" {
				_, _ = fmt.Fprintln(out, "ARM_RECORDED: exit 3 — the store accepted the answer; delivery is unconfirmed, so the ledger records `answered` (delivery unconfirmed)")
			}
			if closeErr := ledger.Close(); closeErr != nil {
				_, _ = fmt.Fprintf(out, "REFUSED: %v\n", closeErr)
				return ExitRefused
			}
			return rc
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

// defaultRunAnswer runs the answer arm through the installed claude-wrapper.
func defaultRunAnswer(argv []string) int {
	if len(argv) == 0 {
		return 1
	}
	cmd := exec.Command(argv[0], argv[1:]...) // #nosec G204 -- argv is built by AnswerArgv.
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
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
	if opts.maxTier != "allowlist" && opts.maxTier != "manager" && opts.maxTier != "operator" {
		return opts, fmt.Sprintf("argument --max-tier: invalid choice: '%s' (choose from 'allowlist', 'manager', 'operator')", opts.maxTier)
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

// writeUsageError prints the refusal the way argparse did: the usage block, then
// `<prog>: error: <message>` on stderr, exit 2.
func writeUsageError(errOut io.Writer, message string) {
	_, _ = fmt.Fprint(errOut, usageText)
	_, _ = fmt.Fprintf(errOut, "gate-answer-check.py: error: %s\n", message)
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
