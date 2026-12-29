// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
)

const (
	stuckSeconds   = 30 * 60
	livenessLive   = "live"
	livenessParked = "parked"
	livenessNone   = "none"
)

var (
	progressStartRe = regexp.MustCompile(`(?m)^# Progress`)
	checkboxRe      = regexp.MustCompile(`^\s*-\s*\[([ xX/])\]`)
	struckRowRe     = regexp.MustCompile(`^\s*-\s*\[ \]\s*~~\[\[[^\]]+\]\]~~`)
	metricsSidRe    = regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)
)

// task carries the frontmatter-derived fields `read_task` returns, plus the
// enrichment fields the gate sets.
type task struct {
	// ID is the vault-api row id the retry checks fetch the page body with.
	ID           string   `json:"id,omitempty"`
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	Phase        string   `json:"phase"`
	DeferDate    string   `json:"defer_date"`
	Session      string   `json:"session"`
	Sessions     []string `json:"sessions"`
	Goals        []string `json:"goals"`
	ProgressHash string `json:"progress_hash"`
	// HasLog is true when the task has a log file (logs/tasks/<name> Log.md):
	// ProgressHash is then the log's dated-entry hash, and the shared snapshot
	// carries a progress_changed_at clock for the row so attention-controller's
	// log change clock survives this writer.
	HasLog bool `json:"-"`
	BlockedBy    string   `json:"blocked_by"`
	Met          string   `json:"met"`
	Flag         string   `json:"flag"`
	FlagSetBy    string   `json:"flag_set_by"`
	ApprovedAt   string   `json:"approved_at"`
	Assignee     string   `json:"assignee"`
	Mtime        float64  `json:"mtime"`
	Stopped      bool     `json:"stopped,omitempty"`

	// Body is the page text when the row read already fetched it, and
	// LastAutoResume the page's typed last_auto_resume stamp (vault-api's
	// record body carries no frontmatter); the retry checks read the gating
	// boxes from Body and the stamp from LastAutoResume, fetching the page
	// lazily through taskPage when the row served ProgressHash and Met.
	Body           string `json:"-"`
	LastAutoResume string `json:"-"`
	PageLoaded     bool   `json:"-"`

	Liveness string `json:"liveness,omitempty"`
	Stuck    bool   `json:"stuck,omitempty"`
}

// sessionIDSet mirrors Python `session_id_set(fm)`.
func sessionIDSet(fm string) []string {
	ids := []string{}
	primary := strings.Trim(fmScalar(fm, "claude_session_id"), `'"`)
	if primary != "" {
		ids = append(ids, primary)
	}
	for _, match := range metricsSidRe.FindAllStringSubmatch(fm, -1) {
		sid := strings.Trim(match[1], `'"`)
		if sid == "" {
			continue
		}
		found := false
		for _, existing := range ids {
			if existing == sid {
				found = true
				break
			}
		}
		if !found {
			ids = append(ids, sid)
		}
	}
	return ids
}

// progressHash mirrors Python `progress_hash(text)`.
func progressHash(text string) string {
	body := progressSectionBody(text)
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])[:16]
}

// progressSectionBody reproduces the Python regex
// `^# Progress\s*\n(.*?)(?=\n# |\Z)` with DOTALL|MULTILINE.
func progressSectionBody(text string) string {
	offset := 0
	for {
		loc := progressStartRe.FindStringIndex(text[offset:])
		if loc == nil {
			return ""
		}
		start := offset + loc[1]
		// `\s*` is greedy and the following literal `\n` must match the LAST
		// newline in the contiguous whitespace run.
		end := start
		lastNewline := -1
		for end < len(text) {
			r, size := runeAt(text, end)
			if !unicode.IsSpace(r) {
				break
			}
			if r == '\n' {
				lastNewline = end
			}
			end += size
		}
		if lastNewline >= 0 {
			rest := text[lastNewline+1:]
			if idx := strings.Index(rest, "\n# "); idx >= 0 {
				return rest[:idx]
			}
			return rest
		}
		offset = offset + loc[1]
	}
}

func runeAt(text string, index int) (rune, int) {
	for _, r := range text[index:] {
		return r, len(string(r))
	}
	return 0, 0
}

// checkboxCount mirrors Python `checkbox_count(text, section)`.
func checkboxCount(text, section string) string {
	body := text
	if section != "" {
		re := regexp.MustCompile(`(?ms)^# ` + regexp.QuoteMeta(section) + `\s*\n(.*?)(?:\n# |\z)`)
		match := re.FindStringSubmatch(text)
		if match == nil {
			return "—"
		}
		body = match[1]
	}
	boxes := []string{}
	for _, line := range strings.Split(body, "\n") {
		hit := checkboxRe.FindStringSubmatch(line)
		if hit == nil || struckRowRe.MatchString(line) {
			continue
		}
		boxes = append(boxes, hit[1])
	}
	if len(boxes) == 0 {
		return "—"
	}
	ticked := 0
	for _, box := range boxes {
		if box == "x" || box == "X" {
			ticked++
		}
	}
	return itoa(ticked) + "/" + itoa(len(boxes))
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// resolveTrackedByMember mirrors Python `resolve_tracked_by_member` over the
// vault's typed task rows.
func resolveTrackedByMember(ctx context.Context, vault string, members []string) ([]*task, []string, error) {
	client := vaultAPIClient()
	vaultName := vaultNameOf(vault)
	rows, err := client.ListVault(ctx, "task", vaultName)
	if err != nil {
		return nil, nil, err
	}
	byName := map[string]pkg.VaultAPIRow{}
	for _, row := range rows {
		byName[taskNameFromRow(row)] = row
	}
	memberSet := map[string]bool{}
	for _, member := range members {
		memberSet[member] = true
	}
	tracked := []*task{}
	matchedSet := map[string]bool{}
	for _, name := range sortedTaskNames(rows) {
		row := byName[name]
		goals := goalsdeclaration.GoalNamesFromEntries(row.Goals)
		admitted := map[string]bool{}
		for _, goal := range goals {
			if memberSet[goal] {
				admitted[goal] = true
			}
		}
		if memberSet[name] {
			admitted[name] = true
		}
		if len(admitted) == 0 {
			continue
		}
		item, ok := taskFromRow(ctx, client, vault, row)
		if !ok {
			continue
		}
		tracked = append(tracked, item)
		for admittedName := range admitted {
			matchedSet[admittedName] = true
		}
	}
	sort.SliceStable(tracked, func(i, j int) bool { return tracked[i].Name < tracked[j].Name })
	matched := make([]string, 0, len(matchedSet))
	for name := range matchedSet {
		matched = append(matched, name)
	}
	sort.Strings(matched)
	return tracked, matched, nil
}

// resolveTracked mirrors Python `resolve_tracked`.
func resolveTracked(ctx context.Context, vault string, members []string) ([]*task, error) {
	tracked, _, err := resolveTrackedByMember(ctx, vault, members)
	return tracked, err
}

// pyTimeISO mirrors Python `datetime.fromtimestamp(ts).astimezone().isoformat(timespec="seconds")`.
func pyTimeISO(seconds float64) string {
	instant := time.Unix(0, int64(seconds*1e9)).In(time.Local)
	return instant.Format("2006-01-02T15:04:05-07:00")
}
