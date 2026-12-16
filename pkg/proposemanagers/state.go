// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// baseSlugPattern folds every run of non-alphanumerics to `-`.
var baseSlugPattern = regexp.MustCompile(`[^a-z0-9]+`)

// BaseSlug is the state slug's base transform: lowercased, runs of
// non-alphanumerics folded to `-`, trimmed.
func BaseSlug(subject string) string {
	return strings.Trim(baseSlugPattern.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

// keySlugPattern is the filesystem-safe key transform.
var keySlugPattern = regexp.MustCompile(`[^a-z0-9._-]+`)

// KeySlug is a filesystem-safe, collision-free name for a card key's state file.
func KeySlug(key string) string {
	base := strings.Trim(keySlugPattern.ReplaceAllString(strings.ToLower(key), "-"), "-")
	sum := sha256.Sum256([]byte(key))
	digest := hex.EncodeToString(sum[:])[:8]
	if base == "" {
		base = "key"
	}
	return base + "-" + digest
}

// StatePath is the state file path for one card key.
func StatePath(stateDir, key string) string {
	return filepath.Join(stateDir, KeySlug(key)+".json")
}

// DefaultStateDir is `~/.claude/state/manager-propose`.
func DefaultStateDir() string {
	return expandHome("~/.claude/state/manager-propose")
}

// LoadState returns the recorded snapshot, a refusal reason, and whether the state
// was refused. An absent file is `(nil, "", false)`.
func LoadState(stateDir, key string) (map[string]any, string, bool) {
	path := StatePath(stateDir, key)
	if _, err := os.Stat(path); err != nil {
		return nil, "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Sprintf(
			"the recorded state at %s is unreadable (%v); run `--clear --goal` to start over",
			path, err,
		), true
	}
	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Sprintf(
			"the recorded state at %s is unreadable (%v); run `--clear --goal` to start over",
			path, err,
		), true
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Sprintf("the recorded state at %s is not an object", path), true
	}
	for _, field := range []string{"row_set", "startability"} {
		value, present := object[field]
		if !present {
			continue
		}
		valid := false
		if field == "row_set" {
			_, valid = value.([]any)
		} else {
			_, valid = value.(map[string]any)
		}
		if !valid {
			return nil, fmt.Sprintf(
				"the recorded state at %s has a %s `%s`; the file is corrupt",
				path, pyTypeName(value), field,
			), true
		}
	}
	if rows, ok := object["row_set"].([]any); ok {
		for _, row := range rows {
			if _, isString := row.(string); !isString {
				return nil, fmt.Sprintf(
					"the recorded state at %s has a non-string row; the file is corrupt", path,
				), true
			}
		}
	}
	if startability, ok := object["startability"].(map[string]any); ok {
		for _, value := range startability {
			if _, isString := value.(string); !isString {
				return nil, fmt.Sprintf(
					"the recorded state at %s has a non-string startability value; the file is corrupt",
					path,
				), true
			}
		}
	}
	return object, "", false
}

// pyTypeName maps a decoded JSON value to Python's `type(x).__name__`.
func pyTypeName(value any) string {
	switch value.(type) {
	case nil:
		return "NoneType"
	case string:
		return "str"
	case bool:
		return "bool"
	case float64:
		return "float"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	default:
		return "object"
	}
}

// stateFile is the on-disk snapshot shape.
type stateFile struct {
	Goal         string            `json:"goal"`
	Vault        string            `json:"vault"`
	DedupKey     string            `json:"dedup_key"`
	CardItemID   string            `json:"card_item_id"`
	RowSet       []string          `json:"row_set"`
	Startability map[string]string `json:"startability"`
	PostedAt     string            `json:"posted_at"`
}

// WriteState records the ask that was posted. Atomic: an interrupted write leaves
// the old state.
func WriteState(stateDir string, candidate Candidate, itemID, now string) (string, error) {
	ctx := context.Background()
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return "", errors.Wrapf(ctx, err, "create state dir %s failed", stateDir)
	}
	postedAt := now
	if postedAt == "" {
		postedAt = time.Now().In(time.Local).Format("2006-01-02T15:04:05-07:00")
	}
	rowSet := append([]string{}, candidate.Rows...)
	startability := make(map[string]string, len(candidate.Rows))
	for _, row := range candidate.Rows {
		startability[row] = candidate.Startability[row]
	}
	payload := stateFile{
		Goal:         candidate.Goal,
		Vault:        candidate.Vault,
		DedupKey:     CardKey(candidate),
		CardItemID:   itemID,
		RowSet:       rowSet,
		Startability: startability,
		PostedAt:     postedAt,
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return "", errors.Wrapf(ctx, err, "encode state failed")
	}
	path := StatePath(stateDir, CardKey(candidate))
	tmp := path + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, buffer.Bytes(), 0o644); err != nil {
		return "", errors.Wrapf(ctx, err, "write state temp %s failed", tmp)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", errors.Wrapf(ctx, err, "replace state %s failed", path)
	}
	return path, nil
}

// ClearState removes BOTH of a goal's snapshots. Returns whether either existed.
func ClearState(stateDir, goal string) bool {
	removed := false
	for _, key := range []string{DedupKey(goal), ApproveDedupKey(goal)} {
		path := StatePath(stateDir, key)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if err := os.Remove(path); err == nil {
			removed = true
		}
	}
	return removed
}

// Verdict answers whether this tick's ask re-posts. Returns `(token, reason)`.
func Verdict(snapshot map[string]any, rows []string, startability map[string]string) (string, string) {
	declined := snapshotStrings(snapshot, "row_set")
	declinedSet := map[string]bool{}
	for _, row := range declined {
		declinedSet[row] = true
	}
	rowSet := map[string]bool{}
	for _, row := range rows {
		rowSet[row] = true
	}
	newRows := []string{}
	for row := range rowSet {
		if !declinedSet[row] {
			newRows = append(newRows, row)
		}
	}
	sort.Strings(newRows)
	if len(newRows) > 0 {
		return "repost", fmt.Sprintf(
			"the candidate set is not a subset of the declined set — %s was not in the declined batch",
			joinRepr(newRows),
		)
	}
	was := snapshotStartability(snapshot)
	reasons := []string{}
	unknown := []string{}
	for _, row := range rows {
		if startability[row] == Unknown {
			unknown = append(unknown, row)
		}
	}
	sort.Strings(unknown)
	if len(unknown) > 0 {
		reasons = append(reasons, fmt.Sprintf(
			"%s carries no readable startability this tick", joinRepr(unknown)))
	}
	becameUnstartable := []string{}
	for _, row := range rows {
		if startability[row] == Unstartable && was[row] == Startable {
			becameUnstartable = append(becameUnstartable, row)
		}
	}
	sort.Strings(becameUnstartable)
	if len(becameUnstartable) > 0 {
		reasons = append(reasons, fmt.Sprintf(
			"%s was startable in the declined snapshot and cannot start now",
			joinRepr(becameUnstartable),
		))
	}
	became := []string{}
	for _, row := range rows {
		if startability[row] == Startable && was[row] == Unstartable {
			became = append(became, row)
		}
	}
	sort.Strings(became)
	if len(became) > 0 {
		reasons = append(reasons, fmt.Sprintf(
			"%s was unstartable in the declined snapshot and can start now", joinRepr(became)))
	}
	if len(reasons) > 0 {
		return "repost", fmt.Sprintf(
			"%s — a set that is not the ask the operator declined re-posts",
			strings.Join(reasons, "; "),
		)
	}
	unrecorded := []string{}
	for _, row := range rows {
		if _, ok := was[row]; !ok {
			unrecorded = append(unrecorded, row)
		}
	}
	sort.Strings(unrecorded)
	if len(unrecorded) > 0 {
		return "suppress", fmt.Sprintf(
			"declined ask %s withheld — no row changed, and %s carries no recorded startability, so no change can be shown",
			snapshotItemID(snapshot), joinRepr(unrecorded),
		)
	}
	moved := []string{}
	for _, row := range rows {
		if was[row] == Unknown {
			moved = append(moved, row)
		}
	}
	sort.Strings(moved)
	if len(moved) > 0 {
		return "suppress", fmt.Sprintf(
			"declined ask %s withheld — %s was recorded UNKNOWN in the declined snapshot and reads startable now; the bound re-posts on a row that was UNSTARTABLE then, so this fails closed",
			snapshotItemID(snapshot), joinRepr(moved),
		)
	}
	return "suppress", fmt.Sprintf(
		"declined ask %s withheld — every row is unchanged and can start",
		snapshotItemID(snapshot),
	)
}

// snapshotStrings reads a string list field from the snapshot, or nil.
func snapshotStrings(snapshot map[string]any, field string) []string {
	values, ok := snapshot[field].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// snapshotStartability reads the startability map from the snapshot.
func snapshotStartability(snapshot map[string]any) map[string]string {
	values, ok := snapshot["startability"].(map[string]any)
	if !ok {
		return map[string]string{}
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		if text, ok := value.(string); ok {
			out[key] = text
		}
	}
	return out
}

// snapshotItemID renders `snapshot.get("card_item_id", "")` as Python's `%s` would.
func snapshotItemID(snapshot map[string]any) string {
	value, ok := snapshot["card_item_id"]
	if !ok {
		return ""
	}
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprint(value)
	}
}

// Compare returns `(token, reason, item_id)` for one candidate.
func Compare(stateDir string, candidate Candidate) (string, string, any) {
	snapshot, refusal, refused := LoadState(stateDir, CardKey(candidate))
	if refused {
		return "refused", refusal, nil
	}
	if snapshot == nil {
		return "nostate", fmt.Sprintf("no declined snapshot recorded for %s", PyRepr(candidate.Goal)), nil
	}
	token, reason := Verdict(snapshot, candidate.Rows, candidate.Startability)
	if itemID, ok := snapshot["card_item_id"]; ok {
		return token, reason, itemID
	}
	return token, reason, ""
}

// PyRepr renders a string the way Python's `repr()` does for the common cases.
func PyRepr(text string) string {
	quote := byte('\'')
	if strings.Contains(text, "'") && !strings.Contains(text, `"`) {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, r := range text {
		switch {
		case r == '\\':
			out.WriteString(`\\`)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case r == rune(quote):
			out.WriteByte('\\')
			out.WriteByte(quote)
		case r < 32 || r == 127:
			fmt.Fprintf(&out, `\x%02x`, r)
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte(quote)
	return out.String()
}

// joinRepr joins Python reprs with `, `.
func joinRepr(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, PyRepr(value))
	}
	return strings.Join(parts, ", ")
}
