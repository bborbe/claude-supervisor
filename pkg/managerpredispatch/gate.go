// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
)

const (
	frontmatterReadLimit = 4096
	stuckSeconds         = 30 * 60
	livenessLive         = "live"
	livenessParked       = "parked"
	livenessNone         = "none"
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
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	Phase        string   `json:"phase"`
	DeferDate    string   `json:"defer_date"`
	Session      string   `json:"session"`
	Sessions     []string `json:"sessions"`
	Goals        []string `json:"goals"`
	ProgressHash string   `json:"progress_hash"`
	BlockedBy    string   `json:"blocked_by"`
	Met          string   `json:"met"`
	Flag         string   `json:"flag"`
	FlagSetBy    string   `json:"flag_set_by"`
	ApprovedAt   string   `json:"approved_at"`
	Assignee     string   `json:"assignee"`
	Mtime        float64  `json:"mtime"`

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

// readTaskGoals mirrors Python `read_task_goals(path)`.
func readTaskGoals(path string) ([]string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	text := strings.ToValidUTF8(string(raw), "�")
	head := text
	if runes := []rune(text); len(runes) > frontmatterReadLimit {
		head = string(runes[:frontmatterReadLimit])
	}
	fm, ok := splitFrontmatter(head)
	if !ok && len([]rune(head)) == frontmatterReadLimit {
		fm, ok = splitFrontmatter(text)
	}
	if !ok {
		return nil, false
	}
	return goalsdeclaration.GoalNames(fm), true
}

// readTask mirrors Python `read_task(path)`.
func readTask(path string) (*task, bool) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, false
	}
	info, err := file.Stat()
	if err != nil {
		return nil, false
	}
	text := strings.ToValidUTF8(string(raw), "�")
	fm, ok := splitFrontmatter(text)
	if !ok {
		return nil, false
	}
	base := pythonBasename(path)
	name := base
	if len(base) >= 3 {
		name = base[:len(base)-3]
	} else {
		name = ""
	}
	blockedBy := ""
	if body := fmListBody(fm, "blocked_by"); body != nil {
		blockedBy = *body
	}
	return &task{
		Name:         name,
		Status:       fmScalar(fm, "status"),
		Phase:        fmScalar(fm, "phase"),
		DeferDate:    fmScalar(fm, "defer_date"),
		Session:      strings.Trim(fmScalar(fm, "claude_session_id"), `'"`),
		Sessions:     sessionIDSet(fm),
		Goals:        goalsdeclaration.GoalNames(fm),
		ProgressHash: progressHash(text),
		BlockedBy:    blockedBy,
		Met:          checkboxCount(text, ""),
		Flag:         fmScalar(fm, "flag"),
		FlagSetBy:    fmScalar(fm, "flag_set_by"),
		ApprovedAt:   fmScalar(fm, "approved_at"),
		Assignee:     fmScalar(fm, "assignee"),
		Mtime:        float64(info.ModTime().UnixNano()) / 1e9,
	}, true
}

// resolveTrackedByMember mirrors Python `resolve_tracked_by_member`.
func resolveTrackedByMember(vault string, members []string) ([]*task, []string, error) {
	tasksDir := filepath.Join(vault, tasksDirname)
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	memberSet := map[string]bool{}
	for _, member := range members {
		memberSet[member] = true
	}
	tracked := []*task{}
	matchedSet := map[string]bool{}
	for _, entry := range names {
		if !strings.HasSuffix(entry, ".md") {
			continue
		}
		name := entry[:len(entry)-3]
		path := filepath.Join(tasksDir, entry)
		goals, ok := readTaskGoals(path)
		if !ok {
			continue
		}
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
		item, ok := readTask(path)
		if !ok {
			continue
		}
		tracked = append(tracked, item)
		for name := range admitted {
			matchedSet[name] = true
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
func resolveTracked(vault string, members []string) ([]*task, error) {
	tracked, _, err := resolveTrackedByMember(vault, members)
	return tracked, err
}

// pyTimeISO mirrors Python `datetime.fromtimestamp(ts).astimezone().isoformat(timespec="seconds")`.
func pyTimeISO(seconds float64) string {
	instant := time.Unix(0, int64(seconds*1e9)).In(time.Local)
	return instant.Format("2006-01-02T15:04:05-07:00")
}
