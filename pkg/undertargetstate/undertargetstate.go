// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package undertargetstate owns the under-target branch's state file, its dedup key, its
// per-row startability snapshot, its re-post verdict and its suppression line.
//
// Four managers hand-rolled all five once, and no two agreed: four derivations of the key,
// two of them carrying a timestamp — which changes every minute, so a re-post of an
// unchanged row set was a different key, the store's suppression never matched, and the
// operator was asked the same question twice. The same drift hit the line: one tick
// dropped the row names, another dropped the capacity line **along with the ask**.
//
// So this package does not accept any of them as free text. It cannot emit a
// non-canonical key, a line missing its parts, or a verdict derived a second way.
//
// Three properties are load-bearing:
//
//   - **The key is over membership, not order.** A re-ranking that names the same rows is
//     not a changed ask, and `set-change` is what the re-post bound is written against.
//   - **`compare` is the bound's one derivation.** An UNKNOWN startability is never read as
//     unstartable (a degraded audit read must re-post, not suppress), and a row that was
//     unstartable then and can start now re-posts even though every row can start now.
//   - **A state with no bit for a row fails closed.** Absence is not the recorded `unknown`:
//     `unknown` re-posts, absence suppresses — and rendering them the same would make one
//     file read two ways.
//
// Exit codes: 0 ok (suppress) · 2 refused · 3 no state recorded · 10 re-post.
package undertargetstate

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
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/askedrows"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

const (
	// Startable, Unstartable and Unknown are the three classification tokens.
	Startable   = "startable"
	Unstartable = "unstartable"
	Unknown     = "unknown"
	// Unrecorded is RENDERED, never accepted: a state written before the startability
	// field existed has no bit for a row, and that absence is not the recorded `unknown`.
	Unrecorded = "(unrecorded)"

	// Refused is a malformed input or an unreadable state; nothing was written.
	Refused = 2
	// NoState is "nothing declined has been recorded".
	NoState = 3
	// Repost is this repo's "this run saw a change" code.
	Repost = 10
)

// slugPattern is the only shape a topic may take; it becomes a filename.
var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// CanonicalKey is the one derivation. Membership only — order must not move the key.
func CanonicalKey(topic string, rows []string) string {
	sorted := append([]string{}, rows...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
	return fmt.Sprintf("under-target:%s:%s", topic, hex.EncodeToString(sum[:])[:16])
}

// Validate returns an error string, or "" — every caller runs this before touching disk.
func Validate(topic string, rows []string) string {
	if topic == "" || !slugPattern.MatchString(topic) {
		return fmt.Sprintf("topic '%s' is not a slug (want ^[a-z0-9][a-z0-9._-]*$)", topic)
	}
	if len(rows) == 0 {
		return "no --row given; an empty row set has no membership to key on"
	}
	for _, row := range rows {
		if strings.TrimSpace(row) == "" {
			return "a --row is empty; the row set must name rows"
		}
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if seen[row] {
			return "the row set repeats a row; membership is a set"
		}
		seen[row] = true
	}
	return ""
}

// state is the file's shape.
type state struct {
	CardItemID   string            `json:"card_item_id"`
	RowSet       []string          `json:"row_set"`
	Startability map[string]string `json:"startability"`
	PostedAt     string            `json:"posted_at"`
}

// serviceStateDir is this service's own state root for name, honouring XDG_STATE_HOME
// exactly as the Python script does.
func serviceStateDir(name string) string {
	return statehome.ServiceStateDir(name)
}

// Run is `under-target-state key|write|read|clear|compare|suppress …`.
func Run(argv []string, out, errOut io.Writer, stateDir string) int {
	if stateDir == "" {
		stateDir = serviceStateDir("manager-under-target")
		if stateDir == "" {
			return refuse(errOut, "cannot resolve the state directory")
		}
	}
	if len(argv) == 0 {
		fmt.Fprintln(errOut, "the following arguments are required: cmd")
		return Refused
	}
	verb := argv[0]
	parsed := parse(argv[1:])

	if len(parsed.positional) > 0 {
		fmt.Fprintf(errOut, "usage: under-target-state %s: error: unrecognized arguments: %s\n",
			verb, strings.Join(parsed.positional, " "))
		return Refused
	}
	// ⚠️ argparse refuses an unknown flag BEFORE the verb runs, and every subcommand here
	// declares its own set. A parser that ignored them would silently accept `--stat-dir`
	// (a typo) and write to the live store — the failure this flag exists to prevent.
	if unknown := unknownFlag(verb, parsed); unknown != "" {
		fmt.Fprintf(errOut, "usage: under-target-state %s: error: unrecognized arguments: --%s\n", verb, unknown)
		return Refused
	}
	// `--state-dir` is the flag the tests and probes use; it must beat the default.
	if override := parsed.single["state-dir"]; override != "" {
		stateDir = override
	}

	switch verb {
	case "key":
		return cmdKey(parsed, out, errOut)
	case "write":
		return cmdWrite(parsed, out, errOut, stateDir)
	case "read":
		return cmdRead(parsed, out, errOut, stateDir)
	case "clear":
		return cmdClear(parsed, out, errOut, stateDir)
	case "compare":
		return cmdCompare(parsed, out, errOut, stateDir)
	case "suppress":
		return cmdSuppress(parsed, out, errOut)
	}
	fmt.Fprintf(errOut, "invalid choice: '%s'\n", verb)
	return Refused
}

// args is the parsed argv: repeated flags keep their order.
type args struct {
	single   map[string]string
	repeated map[string][]string
	boolean  map[string]bool
	// positional holds any token that was not a flag, so Run can refuse it the way
	// argparse does instead of dropping it.
	positional []string
}

// parse reads `--name value`, `--name=value`, repeated `--row`, and `--json`.
func parse(argv []string) *args {
	parsed := &args{single: map[string]string{}, repeated: map[string][]string{}, boolean: map[string]bool{}}
	repeatable := map[string]bool{"row": true, "startable": true, "unstartable": true, "unknown": true}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if !strings.HasPrefix(arg, "--") {
			// ⚠️ argparse refuses a positional token it did not declare (`error:
			// unrecognized arguments: foo`, exit 2). A parser that skipped it would run the
			// verb with the token silently dropped — a typo'd flag becomes no flag.
			parsed.positional = append(parsed.positional, arg)
			continue
		}
		name := strings.TrimPrefix(arg, "--")
		value := ""
		if equals := strings.Index(name, "="); equals >= 0 {
			value = name[equals+1:]
			name = name[:equals]
		} else if index+1 < len(argv) && !strings.HasPrefix(argv[index+1], "--") {
			value = argv[index+1]
			index++
		} else {
			parsed.boolean[name] = true
			continue
		}
		if repeatable[name] {
			parsed.repeated[name] = append(parsed.repeated[name], value)
			continue
		}
		parsed.single[name] = value
	}
	return parsed
}

// allowedFlags is argparse's per-subcommand flag set.
var allowedFlags = map[string]map[string]bool{
	"key":     {"topic": true, "row": true, "state-dir": true},
	"write":   {"topic": true, "row": true, "state-dir": true, "startable": true, "unstartable": true, "unknown": true, "item-id": true, "now": true},
	"read":    {"topic": true, "row": true, "state-dir": true, "json": true},
	"clear":   {"topic": true, "row": true, "state-dir": true},
	"compare": {"topic": true, "row": true, "state-dir": true, "startable": true, "unstartable": true, "unknown": true},
	"suppress": {"topic": true, "row": true, "state-dir": true, "item-id": true, "live": true,
		"target": true},
}

// unknownFlag returns the first flag the verb does not declare.
func unknownFlag(verb string, parsed *args) string {
	allowed := allowedFlags[verb]
	for name := range parsed.single {
		if !allowed[name] {
			return name
		}
	}
	for name := range parsed.repeated {
		if !allowed[name] {
			return name
		}
	}
	for name := range parsed.boolean {
		if !allowed[name] {
			return name
		}
	}
	return ""
}

// integer parses a flag argparse declares as `type=int`, refusing anything else the way
// argparse does — a usage error, not the script's own refusal.
func integer(value string) (int, bool) {
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

// refuse prints the Python's refusal shape and returns its exit code.
func refuse(errOut io.Writer, message string) int {
	fmt.Fprintf(errOut, "REFUSED: %s\n", message)
	return Refused
}

// readClassification is the caller's per-row classification.
func readClassification(parsed *args) (map[string]string, string) {
	seen := map[string]string{}
	for _, token := range []string{Startable, Unstartable, Unknown} {
		for _, row := range parsed.repeated[token] {
			if strings.TrimSpace(row) == "" {
				return nil, "a startability is empty; it must name the row it classifies"
			}
			if previous, ok := seen[row]; ok {
				return nil, fmt.Sprintf(
					"row '%s' is classified twice (%s and %s); a row carries one startability",
					row, previous, token)
			}
			seen[row] = token
		}
	}
	return seen, ""
}

// validateStartability requires the classification and the row set to be the SAME set.
func validateStartability(rows []string, seen map[string]string) string {
	rowSet := map[string]bool{}
	for _, row := range rows {
		rowSet[row] = true
	}
	missing := []string{}
	for _, row := range rows {
		if _, ok := seen[row]; !ok {
			missing = append(missing, row)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Sprintf("no startability for %s; a snapshot without a bit for every row "+
			"is the fail-closed state and cannot be told from a decision", quoteAll(missing))
	}
	extra := []string{}
	for row := range seen {
		if !rowSet[row] {
			extra = append(extra, row)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return fmt.Sprintf("a startability for %s, which is not in the row set; the "+
			"snapshot and the row set are the same set", quoteAll(extra))
	}
	return ""
}

// quoteAll renders `'a', 'b'` the way the Python's `", ".join(repr(...))` does.
func quoteAll(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, "'"+value+"'")
	}
	return strings.Join(quoted, ", ")
}

// statePath is the one place a topic becomes a filename.
func statePath(dir, topic string) string { return filepath.Join(dir, topic+".json") }

// stateReadPath resolves the state file for reading: moved first, then the
// pre-move default dir when the default moved dir is in use and the file is absent.
func stateReadPath(dir, topic string) string {
	primary := statePath(dir, topic)
	if dir != serviceStateDir("manager-under-target") {
		return primary
	}
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return primary
	}
	legacy := filepath.Join(home, ".claude", "state", "manager-under-target", topic+".json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return primary
}

// writeState writes atomically: a refused or interrupted write leaves the previous state.
func writeState(dir, topic, itemID string, rows []string, startability map[string]string, now string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	stamp := now
	if stamp == "" {
		stamp = time.Now().Format("2006-01-02T15:04:05-07:00")
	}
	bits := map[string]string{}
	for _, row := range rows {
		bits[row] = startability[row]
	}
	payload := state{CardItemID: itemID, RowSet: rows, Startability: bits, PostedAt: stamp}
	encoded, err := encode(payload)
	if err != nil {
		return "", err
	}
	path := statePath(dir, topic)
	temporary := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(temporary, encoded, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(temporary, path); err != nil {
		return "", err
	}
	return path, nil
}

// encode renders the payload the Python's `json.dump(..., indent=2, ensure_ascii=False)`
// plus one newline does — non-ASCII stays bare, and so do `<`, `>` and `&`.
func encode(payload any) ([]byte, error) {
	var buffer strings.Builder
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return []byte(buffer.String()), nil
}

// loadState is the ONE reader. A corrupt file is a refusal with a reason, never a
// traceback: `compare`'s exit code is the branch's decision input, and an uncaught
// decode error exits 1 — a code the rule does not enumerate, which a caller reading only
// 0/3/10 would read as "not suppressed", i.e. post.
func loadState(path string) (*state, string) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Sprintf("the recorded state at %s is unreadable (%v); `… clear` it to start over", path, err)
	}
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Sprintf("the recorded state at %s is unreadable (%v); `… clear` it to start over", path, err)
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Sprintf("the recorded state at %s is not an object", path)
	}
	// The top-level check alone is unfinished: a `startability` that is a list, or a
	// `row_set` that is a string (whose characters `set()` would iterate), both have to
	// refuse HERE rather than at the line that happens to trip.
	loaded := &state{Startability: map[string]string{}}
	if value, present := object["card_item_id"]; present {
		text, isString := value.(string)
		if !isString {
			return nil, fmt.Sprintf("the recorded state at %s has a %s `card_item_id`; the file is corrupt", path, typeName(value))
		}
		loaded.CardItemID = text
	}
	if value, present := object["posted_at"]; present {
		text, isString := value.(string)
		if !isString {
			return nil, fmt.Sprintf("the recorded state at %s has a %s `posted_at`; the file is corrupt", path, typeName(value))
		}
		loaded.PostedAt = text
	}
	if value, present := object["row_set"]; present {
		list, isList := value.([]any)
		if !isList {
			return nil, fmt.Sprintf("the recorded state at %s has a %s `row_set`; the file is corrupt", path, typeName(value))
		}
		for _, entry := range list {
			text, isString := entry.(string)
			if !isString {
				return nil, fmt.Sprintf("the recorded state at %s has a non-string row; the file is corrupt", path)
			}
			loaded.RowSet = append(loaded.RowSet, text)
		}
	}
	if value, present := object["startability"]; present {
		bits, isObject := value.(map[string]any)
		if !isObject {
			return nil, fmt.Sprintf("the recorded state at %s has a %s `startability`; the file is corrupt", path, typeName(value))
		}
		for row, entry := range bits {
			text, isString := entry.(string)
			if !isString {
				return nil, fmt.Sprintf("the recorded state at %s has a non-string startability value; the file is corrupt", path)
			}
			loaded.Startability[row] = text
		}
	}
	return loaded, ""
}

// typeName renders a JSON value's type the way Python's `type(x).__name__` does.
func typeName(value any) string {
	switch value.(type) {
	case string:
		return "str"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	case float64:
		return "int"
	case bool:
		return "bool"
	case nil:
		return "NoneType"
	}
	return "object"
}

// cmdKey prints the canonical dedup key.
func cmdKey(parsed *args, out, errOut io.Writer) int {
	rows := parsed.repeated["row"]
	if message := Validate(parsed.single["topic"], rows); message != "" {
		return refuse(errOut, message)
	}
	fmt.Fprintln(out, CanonicalKey(parsed.single["topic"], rows))
	return 0
}

// cmdWrite records the posted card and its per-row startability.
func cmdWrite(parsed *args, out, errOut io.Writer, dir string) int {
	rows := parsed.repeated["row"]
	if message := Validate(parsed.single["topic"], rows); message != "" {
		return refuse(errOut, message)
	}
	if strings.TrimSpace(parsed.single["item-id"]) == "" {
		return refuse(errOut, "--item-id is empty; the state records which card was posted")
	}
	seen, message := readClassification(parsed)
	if message != "" {
		return refuse(errOut, message)
	}
	if message := validateStartability(rows, seen); message != "" {
		return refuse(errOut, message)
	}
	if err := askedrows.Record(context.Background(), dir, parsed.single["item-id"], rows); err != nil {
		return refuse(errOut, err.Error())
	}
	path, err := writeState(dir, parsed.single["topic"], parsed.single["item-id"], rows, seen, parsed.single["now"])
	if err != nil {
		return refuse(errOut, err.Error())
	}
	fmt.Fprintf(out, "wrote %s\n", path)
	return 0
}

// cmdRead prints the recorded state.
func cmdRead(parsed *args, out, errOut io.Writer, dir string) int {
	topic := parsed.single["topic"]
	// `read` takes no rows, so only the topic half of Validate applies here.
	if topic == "" || !slugPattern.MatchString(topic) {
		return refuse(errOut, fmt.Sprintf("topic '%s' is not a slug (want ^[a-z0-9][a-z0-9._-]*$)", topic))
	}
	path := stateReadPath(dir, topic)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		fmt.Fprintf(errOut, "no state recorded for %s\n", topic)
		return NoState
	}
	loaded, message := loadState(path)
	if message != "" {
		return refuse(errOut, message)
	}
	if parsed.boolean["json"] {
		encoded, err := encode(loaded)
		if err != nil {
			return refuse(errOut, err.Error())
		}
		fmt.Fprint(out, string(encoded))
		return 0
	}
	fmt.Fprintf(out, "card_item_id: %s\n", loaded.CardItemID)
	fmt.Fprintf(out, "posted_at:    %s\n", loaded.PostedAt)
	fmt.Fprintf(out, "key:          %s\n", CanonicalKey(topic, loaded.RowSet))
	parts := make([]string, 0, len(loaded.RowSet))
	for _, row := range loaded.RowSet {
		bit, present := loaded.Startability[row]
		if !present {
			bit = Unrecorded
		}
		parts = append(parts, fmt.Sprintf("'%s'=%s", row, bit))
	}
	rendered := strings.Join(parts, " | ")
	if rendered == "" {
		rendered = "(none)"
	}
	fmt.Fprintf(out, "startability: %s\n", rendered)
	return 0
}

// cmdClear removes the recorded state.
func cmdClear(parsed *args, out, errOut io.Writer, dir string) int {
	topic := parsed.single["topic"]
	if topic == "" || !slugPattern.MatchString(topic) {
		return refuse(errOut, fmt.Sprintf("topic '%s' is not a slug (want ^[a-z0-9][a-z0-9._-]*$)", topic))
	}
	for _, path := range []string{statePath(dir, topic), stateReadPath(dir, topic)} {
		if _, err := os.Stat(path); err == nil {
			if err := os.Remove(path); err != nil {
				return refuse(errOut, err.Error())
			}
		}
	}
	fmt.Fprintf(out, "cleared %s\n", topic)
	return 0
}

// cmdCompare returns the re-post verdict: 0 suppress · 3 nothing declined · 10 re-post.
func cmdCompare(parsed *args, out, errOut io.Writer, dir string) int {
	rows := parsed.repeated["row"]
	if message := Validate(parsed.single["topic"], rows); message != "" {
		return refuse(errOut, message)
	}
	seen, message := readClassification(parsed)
	if message != "" {
		return refuse(errOut, message)
	}
	if message := validateStartability(rows, seen); message != "" {
		return refuse(errOut, message)
	}
	path := stateReadPath(dir, parsed.single["topic"])
	if _, err := os.Stat(path); os.IsNotExist(err) {
		fmt.Fprintf(errOut, "no declined snapshot for %s\n", parsed.single["topic"])
		return NoState
	}
	loaded, message := loadState(path)
	if message != "" {
		return refuse(errOut, message)
	}
	return verdict(loaded, rows, seen, out)
}

// verdict is the bound's ONE derivation: four arms, the first structural and short-circuit,
// the other three collected so a mixed tick names every reason it re-posts.
func verdict(snapshot *state, rows []string, now map[string]string, out io.Writer) int {
	declined := map[string]bool{}
	for _, row := range snapshot.RowSet {
		declined[row] = true
	}
	fresh := []string{}
	for _, row := range rows {
		if !declined[row] {
			fresh = append(fresh, row)
		}
	}
	if len(fresh) > 0 {
		sort.Strings(fresh)
		fmt.Fprintf(out, "REPOST: the candidate set is not a subset of the declined set — "+
			"%s was not in the declined batch\n", quoteAll(fresh))
		return Repost
	}

	reasons := []string{}
	unknown := []string{}
	unstartable := []string{}
	became := []string{}
	for _, row := range rows {
		switch now[row] {
		case Unknown:
			unknown = append(unknown, row)
		case Unstartable:
			unstartable = append(unstartable, row)
		case Startable:
			if snapshot.Startability[row] == Unstartable {
				became = append(became, row)
			}
		}
	}
	sort.Strings(unknown)
	sort.Strings(unstartable)
	sort.Strings(became)
	if len(unknown) > 0 {
		reasons = append(reasons, fmt.Sprintf("%s carries no readable startability this tick", quoteAll(unknown)))
	}
	if len(unstartable) > 0 {
		reasons = append(reasons, fmt.Sprintf("%s cannot start this tick", quoteAll(unstartable)))
	}
	if len(became) > 0 {
		reasons = append(reasons, fmt.Sprintf(
			"%s was unstartable in the declined snapshot and can start now", quoteAll(became)))
	}
	if len(reasons) > 0 {
		fmt.Fprintf(out, "REPOST: %s — a set that is not the ask the operator declined re-posts\n",
			strings.Join(reasons, "; "))
		return Repost
	}

	unrecorded := []string{}
	for _, row := range rows {
		if _, present := snapshot.Startability[row]; !present {
			unrecorded = append(unrecorded, row)
		}
	}
	if len(unrecorded) > 0 {
		sort.Strings(unrecorded)
		fmt.Fprintf(out, "SUPPRESS: declined ask %s withheld — no row changed, and %s "+
			"carries no recorded startability, so no change can be shown\n",
			snapshot.CardItemID, quoteAll(unrecorded))
		return 0
	}

	moved := []string{}
	for _, row := range rows {
		if snapshot.Startability[row] == Unknown {
			moved = append(moved, row)
		}
	}
	if len(moved) > 0 {
		sort.Strings(moved)
		fmt.Fprintf(out, "SUPPRESS: declined ask %s withheld — %s was recorded UNKNOWN in the "+
			"declined snapshot and reads startable now; the bound re-posts on a row that was "+
			"UNSTARTABLE then, so this fails closed\n", snapshot.CardItemID, quoteAll(moved))
		return 0
	}
	fmt.Fprintf(out, "SUPPRESS: declined ask %s withheld — every row is unchanged and can start\n",
		snapshot.CardItemID)
	return 0
}

// cmdSuppress prints the line the rule specifies: item id, the withheld row NAMES, and
// the information. Emitting all three here is the point — the two live failures were a
// line that dropped the names and a tick that dropped the capacity line and the rows.
func cmdSuppress(parsed *args, out, errOut io.Writer) int {
	rows := parsed.repeated["row"]
	if message := Validate(parsed.single["topic"], rows); message != "" {
		return refuse(errOut, message)
	}
	if strings.TrimSpace(parsed.single["item-id"]) == "" {
		return refuse(errOut, "--item-id is empty; the line must name the declined ask")
	}
	liveText, hasLive := parsed.single["live"]
	targetText, hasTarget := parsed.single["target"]
	if !hasLive || !hasTarget {
		// ⚠️ argparse refuses BEFORE the verb runs, so this is a usage error, not the
		// script's own refusal — the Python prints a usage block and exits 2, and a caller
		// that matched on "REFUSED:" would see a different shape from the port.
		fmt.Fprintln(errOut, "usage: under-target-state suppress [-h] --topic TOPIC --item-id ITEM_ID --live LIVE --target TARGET [--row ROW]")
		fmt.Fprintln(errOut, "under-target-state suppress: error: the following arguments are required: --live, --target")
		return Refused
	}
	// ⚠️ Validate BEFORE printing: the Python refuses a non-integer in argparse, before the
	// verb runs, so a refused invocation must emit NO stdout. Printing the first line first
	// produced a suppression line Python never produced — on the path a caller reads as
	// "the ask was withheld", which is the one line this verb exists to make trustworthy.
	live, liveOK := integer(liveText)
	target, targetOK := integer(targetText)
	if !liveOK || !targetOK {
		fmt.Fprintf(errOut, "usage: under-target-state suppress: error: argument --live/--target: invalid int value\n")
		return Refused
	}
	fmt.Fprintf(out, "under-target: suppressed — declined ask %s withheld, row set %s\n",
		parsed.single["item-id"], strings.Join(rows, " | "))
	fmt.Fprintf(out, "workers: %d/%d\n", live, target)
	fmt.Fprintf(out, "ranked: %s\n", strings.Join(rows, " | "))
	return 0
}
