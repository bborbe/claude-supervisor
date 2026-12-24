// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/askedrows"
)

// keySlugPattern is the allowed shape of a card key's slug base.
var keySlugPattern = regexp.MustCompile(`[^a-z0-9._-]+`)

// keySlug is a filesystem-safe, collision-free name for a card key's state file.
func keySlug(key string) string {
	base := keySlugPattern.ReplaceAllString(strings.ToLower(key), "-")
	base = strings.Trim(base, "-")
	sum := sha256.Sum256([]byte(key))
	digest := hex.EncodeToString(sum[:])[:8]
	if base == "" {
		base = "key"
	}
	return base + "-" + digest
}

// statePath is the state file's path for one card key.
func statePath(dir, key string) string {
	return filepath.Join(dir, keySlug(key)+".json")
}

// snapshot is the recorded declined ask.
type snapshot struct {
	cardItemID   any
	hasItemID    bool
	rowSet       []string
	hasRowSet    bool
	startability map[string]string
	hasStartab   bool
}

// typeName renders a JSON value's type the way Python's `type(x).__name__` does.
func typeName(value any) string {
	switch typed := value.(type) {
	case string:
		return "str"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	case float64:
		if typed == math.Trunc(typed) {
			return "int"
		}
		return "float"
	case bool:
		return "bool"
	case nil:
		return "NoneType"
	}
	return "object"
}

// loadState reads the recorded snapshot. A corrupt file is a refusal with a reason,
// never a traceback.
func loadState(dir, legacyDir, key string) (*snapshot, string) {
	path := statePath(dir, key)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) && legacyDir != "" {
			legacy := statePath(legacyDir, key)
			if _, legacyErr := os.Stat(legacy); legacyErr == nil {
				path = legacy
			} else if !os.IsNotExist(legacyErr) {
				return nil, fmt.Sprintf(
					"the recorded state at %s is unreadable (%v); run `--clear --goal` to start over",
					legacy, legacyErr)
			}
		}
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, ""
		}
		return nil, fmt.Sprintf(
			"the recorded state at %s is unreadable (%v); run `--clear --goal` to start over",
			path, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Sprintf(
			"the recorded state at %s is unreadable (%v); run `--clear --goal` to start over",
			path, err)
	}
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Sprintf(
			"the recorded state at %s is unreadable (%v); run `--clear --goal` to start over",
			path, err)
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Sprintf("the recorded state at %s is not an object", path)
	}
	if value, present := object["row_set"]; present {
		if _, isList := value.([]any); !isList {
			return nil, fmt.Sprintf("the recorded state at %s has a %s `row_set`; the file is corrupt",
				path, typeName(value))
		}
	}
	if value, present := object["startability"]; present {
		if _, isObject := value.(map[string]any); !isObject {
			return nil, fmt.Sprintf("the recorded state at %s has a %s `startability`; the file is corrupt",
				path, typeName(value))
		}
	}
	loaded := &snapshot{startability: map[string]string{}}
	if value, present := object["card_item_id"]; present {
		loaded.cardItemID = value
		loaded.hasItemID = true
	}
	if value, present := object["row_set"]; present {
		loaded.hasRowSet = true
		for _, entry := range value.([]any) {
			text, isString := entry.(string)
			if !isString {
				return nil, fmt.Sprintf("the recorded state at %s has a non-string row; the file is corrupt", path)
			}
			loaded.rowSet = append(loaded.rowSet, text)
		}
	}
	if value, present := object["startability"]; present {
		loaded.hasStartab = true
		for row, entry := range value.(map[string]any) {
			text, isString := entry.(string)
			if !isString {
				return nil, fmt.Sprintf(
					"the recorded state at %s has a non-string startability value; the file is corrupt", path)
			}
			loaded.startability[row] = text
		}
	}
	return loaded, ""
}

// itemIDString renders card_item_id the way Python's `%s` does, "" when absent.
func (s *snapshot) itemIDString() string {
	if !s.hasItemID || s.cardItemID == nil {
		return ""
	}
	switch typed := s.cardItemID.(type) {
	case string:
		return typed
	case float64:
		if typed == math.Trunc(typed) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprintf("%v", typed)
	default:
		return fmt.Sprintf("%v", typed)
	}
}

// writeState records the ask that was posted. Atomic: an interrupted write leaves the
// old state.
func (r *runner) writeState(item candidate, itemID string, now string) (string, error) {
	if err := os.MkdirAll(r.env.stateDir, 0o700); err != nil {
		return "", err
	}
	postedAt := now
	if postedAt == "" {
		postedAt = time.Now().Format("2006-01-02T15:04:05-07:00")
	}
	bits := map[string]string{}
	for _, title := range item.Rows {
		bits[title] = item.Startability[title]
	}
	payload := stateFile{
		Goal:         item.Goal,
		Vault:        item.Vault,
		DedupKey:     cardKey(item),
		CardItemID:   itemID,
		RowSet:       append([]string{}, item.Rows...),
		Startability: bits,
		PostedAt:     postedAt,
	}
	encoded, err := encodeState(payload)
	if err != nil {
		return "", err
	}
	// The state file is replaced when the goal is proposed again; the log keeps the answer.
	if err := askedrows.Record(context.Background(), r.env.stateDir, itemID, []string{item.Goal}); err != nil {
		return "", err
	}
	path := statePath(r.env.stateDir, cardKey(item))
	temporary := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(temporary, encoded, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(temporary, path); err != nil {
		return "", err
	}
	return path, nil
}

// stateFile is the on-disk snapshot shape, fields in Python dict order.
type stateFile struct {
	Goal         string            `json:"goal"`
	Vault        string            `json:"vault"`
	DedupKey     string            `json:"dedup_key"`
	CardItemID   string            `json:"card_item_id"`
	RowSet       []string          `json:"row_set"`
	Startability map[string]string `json:"startability"`
	PostedAt     string            `json:"posted_at"`
}

// encodeState renders the payload the Python's `json.dump(..., indent=2,
// ensure_ascii=False)` plus one newline does.
func encodeState(payload stateFile) ([]byte, error) {
	var buffer strings.Builder
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return []byte(buffer.String()), nil
}

// clearState removes both of a goal's snapshots, reporting whether either existed.
func (r *runner) clearState(goal string) bool {
	removed := false
	for _, key := range []string{dedupKey(goal), approveDedupKey(goal)} {
		for _, dir := range []string{r.env.stateDir, r.env.legacyStateDir} {
			if dir == "" {
				continue
			}
			path := statePath(dir, key)
			if _, err := os.Stat(path); err == nil {
				if os.Remove(path) == nil {
					removed = true
				}
			}
		}
	}
	return removed
}

// pyRepr renders a string the way Python's `repr` does for the common case.
func pyRepr(value string) string {
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = '"'
	}
	var builder strings.Builder
	builder.WriteByte(quote)
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if r == rune(quote) {
				builder.WriteByte('\\')
				builder.WriteRune(r)
			} else if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&builder, `\x%02x`, r)
			} else {
				builder.WriteRune(r)
			}
		}
	}
	builder.WriteByte(quote)
	return builder.String()
}

// quoteAll renders `'a', 'b'` the way the Python's `", ".join(repr(...))` does.
func quoteAll(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, pyRepr(value))
	}
	return strings.Join(quoted, ", ")
}

// verdict derives whether this tick's ask re-posts: the four arms, one derivation.
func verdict(snap *snapshot, rows []string, startability map[string]string) (string, string) {
	declined := map[string]bool{}
	for _, row := range snap.rowSet {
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
		return "repost", fmt.Sprintf(
			"the candidate set is not a subset of the declined set — %s was not in the declined batch",
			quoteAll(fresh))
	}
	if reasons := repostReasons(snap, rows, startability); len(reasons) > 0 {
		return "repost", fmt.Sprintf(
			"%s — a set that is not the ask the operator declined re-posts",
			strings.Join(reasons, "; "))
	}
	unrecorded := []string{}
	for _, row := range rows {
		if _, present := snap.startability[row]; !present {
			unrecorded = append(unrecorded, row)
		}
	}
	if len(unrecorded) > 0 {
		sort.Strings(unrecorded)
		return "suppress", fmt.Sprintf(
			"declined ask %s withheld — no row changed, and %s carries no recorded startability, "+
				"so no change can be shown",
			snap.itemIDString(), quoteAll(unrecorded))
	}
	moved := []string{}
	for _, row := range rows {
		if snap.startability[row] == Unknown {
			moved = append(moved, row)
		}
	}
	if len(moved) > 0 {
		sort.Strings(moved)
		return "suppress", fmt.Sprintf(
			"declined ask %s withheld — %s was recorded UNKNOWN in the declined snapshot and "+
				"reads startable now; the bound re-posts on a row that was UNSTARTABLE then, so "+
				"this fails closed",
			snap.itemIDString(), quoteAll(moved))
	}
	return "suppress", fmt.Sprintf(
		"declined ask %s withheld — every row is unchanged and can start", snap.itemIDString())
}

// repostReasons collects arms 2–4: an unreadable startability this tick, a row that was
// startable in the snapshot and cannot start now, and one that was unstartable and can
// start now.
func repostReasons(snap *snapshot, rows []string, startability map[string]string) []string {
	reasons := []string{}
	unknown := []string{}
	becameUnstartable := []string{}
	became := []string{}
	for _, row := range rows {
		switch startability[row] {
		case Unknown:
			unknown = append(unknown, row)
		case Unstartable:
			if snap.startability[row] == Startable {
				becameUnstartable = append(becameUnstartable, row)
			}
		case Startable:
			if snap.startability[row] == Unstartable {
				became = append(became, row)
			}
		}
	}
	sort.Strings(unknown)
	sort.Strings(becameUnstartable)
	sort.Strings(became)
	if len(unknown) > 0 {
		reasons = append(reasons,
			fmt.Sprintf("%s carries no readable startability this tick", quoteAll(unknown)))
	}
	if len(becameUnstartable) > 0 {
		reasons = append(reasons, fmt.Sprintf(
			"%s was startable in the declined snapshot and cannot start now",
			quoteAll(becameUnstartable)))
	}
	if len(became) > 0 {
		reasons = append(reasons, fmt.Sprintf(
			"%s was unstartable in the declined snapshot and can start now", quoteAll(became)))
	}
	return reasons
}

// compareResult is one candidate's declined-ask verdict.
type compareResult struct {
	token  string
	reason string
	itemID any
}

// compare answers one candidate's verdict.
func (r *runner) compare(item candidate) compareResult {
	snap, errMessage := loadState(r.env.stateDir, r.env.legacyStateDir, cardKey(item))
	if errMessage != "" {
		return compareResult{token: "refused", reason: errMessage, itemID: nil}
	}
	if snap == nil {
		return compareResult{
			token:  "nostate",
			reason: "no declined snapshot recorded for " + pyRepr(item.Goal),
			itemID: nil,
		}
	}
	token, reason := verdict(snap, item.Rows, item.Startability)
	var itemID any = ""
	if snap.hasItemID && snap.cardItemID != nil {
		itemID = snap.cardItemID
	}
	return compareResult{token: token, reason: reason, itemID: itemID}
}
