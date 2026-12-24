// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package waitingapproval is the Go port of `scripts/waiting-approval-state.py`: the
// waiting-approval card's dedup key and its state file, one owner.
//
// The key is over the row set's membership and the topic, never its order, and it is
// prefixless on purpose — the under-target card carries `under-target:<topic>:<digest>`,
// and dropping the prefix here is what keeps the two from being mistaken for one another
// at the point of use. The topic still enters the digest: the store scopes suppression on
// `dedup_key` within a live `producer_id`, and a producer id resolves to the asking
// session, never to a topic, so two topics deriving the same rows-only key through one
// session would have the store suppress the second card against the first.
//
// The state file exists because the posting rule is *poll before you post* and `poll`
// takes an item id, not a key: `write` on post, `read` before posting.
package waitingapproval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/askedrows"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Placeholder is the literal the drive leg handed over at ticks 90 and 91
// (2026-10-03, topic `manager-layer`). It is a frozen historical input, kept because
// `verify` must recognise it: a caller reproducing the old template from memory is
// precisely the case the refusal exists for. Do not "re-sync" it with any live template.
const Placeholder = "<the round's waiting-approval row set>"

// Exit codes, the Python's own.
const (
	// ExitOK is a verb that did its work.
	ExitOK = 0
	// ExitRefused is malformed input with nothing written.
	ExitRefused = 2
	// ExitNoState is `read` finding no record for the topic.
	ExitNoState = 3
)

// slugRe bounds a topic to a slug, so a topic can never build a path.
var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// State is one recorded post. The field order is the file's own: the record is written
// and re-read by this package, and `read --json` must render it in the order the Python
// wrote it, which a map would not preserve.
type State struct {
	CardItemID string   `json:"card_item_id"`
	Key        string   `json:"key"`
	RowSet     []string `json:"row_set"`
	PostedAt   string   `json:"posted_at"`
}

// Config is the environment a verb runs against. StateDir is a field rather than a
// constant so a test points the package at a temp dir instead of the live store.
type Config struct {
	// StateDir holds one `<topic>.json` per recorded card.
	StateDir string
	// Now supplies the posted_at stamp when the caller gives none.
	Now func() time.Time
}

// DefaultStateDir is this service's own store for the card's record — outside
// `~/.claude/state`, which belongs to the claude-wrapper daemon — honouring
// `XDG_STATE_HOME` exactly as the Python it replaced did.
func DefaultStateDir() string {
	return statehome.ServiceStateDir("manager-waiting-approval")
}

// CanonicalKey is the one derivation: membership and topic, so a re-ranking that names
// the same rows is not a changed ask and must not move the key.
func CanonicalKey(topic string, rows []string) string {
	sorted := append([]string{}, rows...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(append([]string{topic}, sorted...), "\n")))
	return hex.EncodeToString(sum[:])[:16]
}

// ValidateTopic returns an error string when the topic is not a slug, else "".
func ValidateTopic(topic string) string {
	if topic == "" || !slugRe.MatchString(topic) {
		return fmt.Sprintf("topic %s is not a slug (want ^[a-z0-9][a-z0-9._-]*$)", pyRepr(topic))
	}
	return ""
}

// tracedRe is a card entry's ` — closes SC1` suffix. A row is looked up by its page title,
// so an entry's whole text would record a card nobody finds.
var tracedRe = regexp.MustCompile(` — (?:closes|supports) (?:SC|DoD|G)\s*\d`)

// pyRepr renders a string the way the Python's `%r` did, so the refusal text is the one
// callers already grep for: single quotes, switching to double only when the value itself
// carries a single quote and no double one.
func pyRepr(value string) string {
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		return `"` + value + `"`
	}
	return "'" + value + "'"
}

// ValidateRows returns an error string when the row set cannot be keyed on, else "".
func ValidateRows(rows []string) string {
	if len(rows) == 0 {
		return "no --row given; an empty row set has no membership to key on"
	}
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row) == "" {
			return "a --row is empty; the row set must name rows"
		}
		if tracedRe.MatchString(row) {
			return fmt.Sprintf("--row %s carries its criterion; pass the bare page title", pyRepr(row))
		}
		if _, dup := seen[row]; dup {
			return "the row set repeats a row; membership is a set"
		}
		seen[row] = struct{}{}
	}
	return ""
}

// StatePath is where one topic's record lives.
func StatePath(cfg Config, topic string) string {
	return filepath.Join(cfg.StateDir, topic+".json")
}

// WriteState records a posted card atomically: a refused or interrupted write leaves the
// previous state intact. An empty now means the caller gave none and the clock decides.
func WriteState(ctx context.Context, cfg Config, topic, itemID string, rows []string, now string) (string, error) {
	if err := os.MkdirAll(cfg.StateDir, 0o750); err != nil {
		return "", errors.Wrapf(ctx, err, "create state dir %q failed", cfg.StateDir)
	}
	stamp := now
	if stamp == "" {
		clock := cfg.Now
		if clock == nil {
			clock = time.Now
		}
		stamp = clock().Format(time.RFC3339)
	}
	state := State{
		CardItemID: itemID,
		Key:        CanonicalKey(topic, rows),
		RowSet:     rows,
		PostedAt:   stamp,
	}
	path := StatePath(cfg, topic)
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	file, err := os.Create(tmp) // #nosec G304 -- the path is built from a validated slug.
	if err != nil {
		return "", errors.Wrapf(ctx, err, "create %q failed", tmp)
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if encodeErr := encoder.Encode(state); encodeErr != nil {
		_ = file.Close()
		return "", errors.Wrapf(ctx, encodeErr, "encode state failed")
	}
	if closeErr := file.Close(); closeErr != nil {
		return "", errors.Wrapf(ctx, closeErr, "close %q failed", tmp)
	}
	if renameErr := os.Rename(tmp, path); renameErr != nil {
		return "", errors.Wrapf(ctx, renameErr, "rename %q to %q failed", tmp, path)
	}
	return path, nil
}

// readStatePath resolves the record for reading, falling back to the pre-move
// dir only when the default moved dir is in use and the moved file is absent.
func readStatePath(cfg Config, topic string) string {
	primary := StatePath(cfg, topic)
	if cfg.StateDir != DefaultStateDir() {
		return primary
	}
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return primary
	}
	legacy := filepath.Join(home, ".claude", "state", "manager-waiting-approval", topic+".json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return primary
}

// ReadState loads one topic's record. A missing record is reported separately from an
// unreadable one: the caller renders the first as "no state recorded" and the second as a
// refusal, because "there is nothing" and "could not tell" are different answers.
func ReadState(ctx context.Context, cfg Config, topic string) (State, bool, error) {
	path := readStatePath(cfg, topic)
	data, err := os.ReadFile(path) // #nosec G304 -- the path is built from a validated slug.
	if err != nil {
		if os.IsNotExist(err) {
			return State{}, false, nil
		}
		return State{}, false, errors.Wrapf(ctx, err, "read %q failed", path)
	}
	var state State
	if unmarshalErr := json.Unmarshal(data, &state); unmarshalErr != nil {
		return State{}, false, errors.Wrapf(ctx, unmarshalErr, "unmarshal %q failed", path)
	}
	return state, true, nil
}

// Run dispatches one verb. argv is the argument list after the subcommand name.
func Run(ctx context.Context, cfg Config, argv []string, out, errOut io.Writer) int {
	if len(argv) == 0 {
		_, _ = fmt.Fprintln(errOut, "usage: waiting-approval-state {key,verify,write,log,read,clear} ...")
		return ExitRefused
	}
	verb, flags := argv[0], argv[1:]
	switch verb {
	case "key":
		return cmdKey(flags, out, errOut)
	case "verify":
		return cmdVerify(flags, out, errOut)
	case "write":
		return cmdWrite(ctx, cfg, flags, out, errOut)
	case "log":
		return cmdLog(ctx, cfg, flags, out, errOut)
	case "read":
		return cmdRead(ctx, cfg, flags, out, errOut)
	case "clear":
		return cmdClear(cfg, flags, out, errOut)
	default:
		_, _ = fmt.Fprintf(errOut, "unknown verb %q\n", verb)
		return ExitRefused
	}
}

// refuse prints the Python's refusal shape: one `REFUSED:` line on stderr, exit 2.
func refuse(errOut io.Writer, msg string) int {
	_, _ = fmt.Fprintf(errOut, "REFUSED: %s\n", msg)
	return ExitRefused
}

func cmdKey(argv []string, out, errOut io.Writer) int {
	topic, rows, _, parseErr := parseFlags(argv)
	if parseErr != "" {
		return refuse(errOut, parseErr)
	}
	if err := ValidateTopic(topic); err != "" {
		return refuse(errOut, err)
	}
	if err := ValidateRows(rows); err != "" {
		return refuse(errOut, err)
	}
	_, _ = fmt.Fprintln(out, CanonicalKey(topic, rows))
	return ExitOK
}

func cmdVerify(argv []string, out, errOut io.Writer) int {
	topic, rows, opts, parseErr := parseFlags(argv)
	if parseErr != "" {
		return refuse(errOut, parseErr)
	}
	if err := ValidateTopic(topic); err != "" {
		return refuse(errOut, err)
	}
	if err := ValidateRows(rows); err != "" {
		return refuse(errOut, err)
	}
	given := strings.TrimSpace(opts.dedupKey)
	if given == "" {
		return refuse(errOut, "--dedup-key is empty; derive it with "+
			"`waiting-approval-state.py key --topic <topic> --row …`")
	}
	expected := CanonicalKey(topic, rows)
	if given == Placeholder {
		return refuse(errOut, "--dedup-key is the `Card (1)` template's placeholder, not a key — "+
			"derive the real one: waiting-approval-state.py key --topic <topic> --row <row> …")
	}
	if given != expected {
		return refuse(errOut, fmt.Sprintf("--dedup-key %s is not this row set's key (%s) — derive it: "+
			"waiting-approval-state.py key --topic <topic> --row <row> …", pyRepr(given), expected))
	}
	_, _ = fmt.Fprintf(out, "OK: %s is this row set's key\n", expected)
	return ExitOK
}

func cmdWrite(ctx context.Context, cfg Config, argv []string, out, errOut io.Writer) int {
	topic, rows, opts, parseErr := parseFlags(argv)
	if parseErr != "" {
		return refuse(errOut, parseErr)
	}
	if err := ValidateTopic(topic); err != "" {
		return refuse(errOut, err)
	}
	if err := ValidateRows(rows); err != "" {
		return refuse(errOut, err)
	}
	if strings.TrimSpace(opts.itemID) == "" {
		return refuse(errOut, "--item-id is empty; the state records which card was posted")
	}
	if err := askedrows.Record(ctx, cfg.StateDir, opts.itemID, rows); err != nil {
		return refuse(errOut, fmt.Sprintf("could not log the card: %v", err))
	}
	path, err := WriteState(ctx, cfg, topic, opts.itemID, rows, opts.now)
	if err != nil {
		return refuse(errOut, fmt.Sprintf("could not write the state: %v", err))
	}
	_, _ = fmt.Fprintf(out, "wrote %s\n", path)
	return ExitOK
}

// cmdLog records a card that keeps its state elsewhere, so its rows are found like those of
// every other approval card.
func cmdLog(ctx context.Context, cfg Config, argv []string, out, errOut io.Writer) int {
	_, rows, opts, parseErr := parseFlags(argv)
	if parseErr != "" {
		return refuse(errOut, parseErr)
	}
	if err := ValidateRows(rows); err != "" {
		return refuse(errOut, err)
	}
	if strings.TrimSpace(opts.itemID) == "" {
		return refuse(errOut, "--item-id is empty; the log records which card was posted")
	}
	if err := askedrows.Record(ctx, cfg.StateDir, opts.itemID, rows); err != nil {
		return refuse(errOut, fmt.Sprintf("could not log the card: %v", err))
	}
	_, _ = fmt.Fprintf(out, "logged %s\n", opts.itemID)
	return ExitOK
}

func cmdRead(ctx context.Context, cfg Config, argv []string, out, errOut io.Writer) int {
	topic, _, opts, parseErr := parseFlags(argv)
	if parseErr != "" {
		return refuse(errOut, parseErr)
	}
	if err := ValidateTopic(topic); err != "" {
		return refuse(errOut, err)
	}
	state, found, err := ReadState(ctx, cfg, topic)
	if err != nil {
		// An unparseable record is a refusal, not a crash: the contract is that this
		// command never emits a value it cannot stand behind, and a crash reads as a
		// broken tool rather than as a damaged store — the second is the actionable one.
		return refuse(errOut, fmt.Sprintf(
			"the recorded state for %s is unreadable (%v) — nothing printed; "+
				"re-post the card to rewrite it", topic, err))
	}
	if !found {
		_, _ = fmt.Fprintf(errOut, "no state recorded for %s\n", topic)
		return ExitNoState
	}
	// Validate before EITHER render, --json included: a raw dump returns the record
	// verbatim, so a check placed after it leaves the empty-set failure reachable
	// through a flag — the same defect one branch over.
	if err := ValidateRows(state.RowSet); err != "" {
		return refuse(errOut, fmt.Sprintf(
			"the recorded state for %s is unusable (%s) — nothing printed; "+
				"re-post the card to rewrite it", topic, err))
	}
	if opts.json {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(state); err != nil {
			return refuse(errOut, fmt.Sprintf("could not render the state: %v", err))
		}
		return ExitOK
	}
	derived := CanonicalKey(topic, state.RowSet)
	_, _ = fmt.Fprintf(out, "card_item_id: %s\n", state.CardItemID)
	_, _ = fmt.Fprintf(out, "posted_at:    %s\n", state.PostedAt)
	_, _ = fmt.Fprintf(out, "row_set:      %s\n", strings.Join(state.RowSet, " | "))
	_, _ = fmt.Fprintf(out, "key (derived): %s\n", derived)
	if state.Key != "" && state.Key != derived {
		// A hand-edited record, or a derivation that moved under it. Say so rather than
		// silently preferring one of the two.
		_, _ = fmt.Fprintf(out, "⚠️ recorded key %s disagrees with the derived %s — the record was edited, "+
			"or the derivation changed since it was written\n", state.Key, derived)
	}
	return ExitOK
}

func cmdClear(cfg Config, argv []string, out, errOut io.Writer) int {
	topic, _, _, parseErr := parseFlags(argv)
	if parseErr != "" {
		return refuse(errOut, parseErr)
	}
	if err := ValidateTopic(topic); err != "" {
		return refuse(errOut, err)
	}
	path := StatePath(cfg, topic)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return refuse(errOut, fmt.Sprintf("could not clear the state: %v", err))
	}
	_, _ = fmt.Fprintf(out, "cleared %s\n", topic)
	return ExitOK
}

// options carries the flags the verbs share.
type options struct {
	dedupKey string
	itemID   string
	now      string
	json     bool
}

// parseFlags reads the Python's own flag set. `--row` repeats and accumulates; an empty
// row set is a refusal with a reason, never a usage error, so nothing here requires it.
//
// Unknown flags and a valueless trailing flag are refusals, not silent no-ops: argparse
// exited 2 on both, and ignoring them would let `--rowss a` derive a key over the wrong
// row set with exit 0. `--json` is a store_true flag and never consumes the next token.
func parseFlags(argv []string) (string, []string, options, string) {
	var topic string
	var rows []string
	var opts options
	for i := 0; i < len(argv); i++ {
		name := argv[i]
		if !strings.HasPrefix(name, "--") {
			return "", nil, options{}, fmt.Sprintf("unrecognized argument %s", pyRepr(name))
		}
		value := ""
		hasValue := false
		if eq := strings.Index(name, "="); eq >= 0 {
			name, value, hasValue = name[:eq], name[eq+1:], true
		}
		if name == "--json" {
			opts.json = true
			continue
		}
		if !hasValue {
			if i+1 >= len(argv) {
				return "", nil, options{}, fmt.Sprintf("argument %s: expected one argument", name)
			}
			value = argv[i+1]
			i++
		}
		switch name {
		case "--topic":
			topic = value
		case "--row":
			rows = append(rows, value)
		case "--dedup-key":
			opts.dedupKey = value
		case "--item-id":
			opts.itemID = value
		case "--now":
			opts.now = value
		default:
			return "", nil, options{}, fmt.Sprintf("unrecognized argument %s", pyRepr(name))
		}
	}
	return topic, rows, opts, ""
}
