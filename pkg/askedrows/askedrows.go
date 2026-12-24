// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package askedrows remembers which rows an approval card asked the operator about.
//
// The approval cards (`waiting-approval-state`, `under-target-state`, `propose-managers`)
// each keep one state file per topic or goal, replaced by the next card. That is enough to find the last card and
// not enough to know what the operator ever answered: a declined card is forgotten when the
// next one is posted. Each `write` therefore also appends to a log here, and a reader finds
// every card that named a row. The flagged round logs its per-row cards too; those it posted
// before that are found in the files it keeps for each: the plan that names the row, beside
// the card's id.
//
// A row is known by its page title, so a renamed page has no card any more.
package askedrows

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// logName is the card log inside a state directory. It does not end in `.json`, so nothing
// that lists the per-topic state files reads it as one.
const logName = "cards.jsonl"

// The endings of the two files the flagged round keeps per card
// (`commands/steps/flagged-drive.md` step 4).
const (
	planEnding = ".plan.json"
	itemEnding = ".item"
)

// producers are the state directories of the approval cards.
var producers = []string{"manager-waiting-approval", "manager-under-target", "manager-propose"}

// flaggedDir is the flagged round's state directory. It is kept by a shell step, below
// `$XDG_STATE_HOME`, else below `~/.claude/state`.
const flaggedDir = "flagged-drive"

// card is one posted card. A state file carries the same fields.
type card struct {
	ItemID string   `json:"card_item_id"`
	Rows   []string `json:"row_set"`
	// Goal is what a manager proposal asks about; its rows are only the reason.
	Goal string `json:"goal,omitempty"`
}

// names reports whether the card asked about the row.
func (c card) names(row string) bool {
	if c.Goal != "" {
		return c.Goal == row
	}
	return slices.ContainsFunc(c.Rows, func(entry string) bool { return title(entry) == row })
}

// traced is the ` — closes SC1` a card entry can carry behind the page title.
var traced = regexp.MustCompile(` — (?:closes|supports) (?:SC|DoD|G)\s*\d.*$`)

// title is the page title of a card entry.
func title(entry string) string { return strings.TrimSpace(traced.ReplaceAllString(entry, "")) }

// Record appends one posted card to the log of a state directory.
func Record(ctx context.Context, stateDir, itemID string, rows []string) error {
	line, err := json.Marshal(card{ItemID: itemID, Rows: rows})
	if err != nil {
		return errors.Wrapf(ctx, err, "encode card %s", itemID)
	}
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create state dir %s", stateDir)
	}
	path := filepath.Join(stateDir, logName)
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- a fixed name in the service's own state dir.
	if err != nil {
		return errors.Wrapf(ctx, err, "open %s", path)
	}
	if _, err := file.Write(append(line, '\n')); err != nil {
		_ = file.Close()
		return errors.Wrapf(ctx, err, "append to %s", path)
	}
	if err := file.Close(); err != nil {
		return errors.Wrapf(ctx, err, "close %s", path)
	}
	return nil
}

// DefaultDirs are the state directories cards are recorded in, with the place they had
// before the service moved its state out of `~/.claude/state`.
func DefaultDirs(ctx context.Context) ([]string, error) {
	home, err := statehome.HomeDir()
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "find the card state directories")
	}
	old := filepath.Join(home, ".claude", "state")
	var dirs []string
	for _, producer := range producers {
		dirs = append(dirs, statehome.ServiceStateDir(producer), filepath.Join(old, producer))
	}
	dirs = append(dirs, filepath.Join(old, flaggedDir))
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		dirs = append(dirs, filepath.Join(xdg, flaggedDir))
	}
	return dirs, nil
}

// Answers tells whether the operator already answered a card that named a row.
type Answers struct {
	Dirs []string
	Poll attentionaskpoll.Config
}

// OperatorAnswered returns a card that named the row and was answered, declined, hidden or
// dismissed, or "" when there is none. Such a row is the operator's: approved by name in the
// card's own step, or turned down. An open card, or one that ended untouched, says nothing.
// A card that cannot be read is an error, never "not answered".
func (a Answers) OperatorAnswered(ctx context.Context, row string) (string, error) {
	ids, err := cardsOf(ctx, a.Dirs, row)
	if err != nil {
		return "", err
	}
	for _, id := range ids {
		answered, err := attentionaskpoll.Answered(ctx, a.Poll, id)
		if err != nil {
			return "", errors.Wrapf(ctx, err, "read card %s", id)
		}
		if answered {
			return id, nil
		}
	}
	return "", nil
}

// cardsOf lists the cards that named a row, the latest logged first.
func cardsOf(ctx context.Context, dirs []string, row string) ([]string, error) {
	var ids []string
	for _, dir := range dirs {
		files, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "list %s", dir)
		}
		for _, path := range append(files, filepath.Join(dir, logName)) {
			content, err := os.ReadFile(path) // #nosec G304 -- listed from the service's own state dir.
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, errors.Wrapf(ctx, err, "read %s", path)
			}
			if stem, isPlan := strings.CutSuffix(path, planEnding); isPlan {
				found, err := flaggedCard(ctx, content, stem+itemEnding, row)
				if err != nil {
					return nil, errors.Wrapf(ctx, err, "read a card in %s", path)
				}
				if found != "" && !slices.Contains(ids, found) {
					ids = append(ids, found)
				}
				continue
			}
			records := [][]byte{content}
			if filepath.Base(path) == logName {
				records = bytes.Split(content, []byte("\n"))
			}
			for _, record := range records {
				found, err := decode(ctx, record, row)
				if err != nil {
					return nil, errors.Wrapf(ctx, err, "read a card in %s", path)
				}
				if found != "" && !slices.Contains(ids, found) {
					ids = append(ids, found)
				}
			}
		}
	}
	slices.Reverse(ids)
	return ids, nil
}

// decode returns the card's id when it named the row. A damaged record is an error only
// when it may be about this row, so one bad line does not stop every other decision.
func decode(ctx context.Context, record []byte, row string) (string, error) {
	if len(bytes.TrimSpace(record)) == 0 {
		return "", nil
	}
	var posted card
	if err := json.Unmarshal(record, &posted); err != nil {
		return "", damaged(ctx, err, record, row)
	}
	if !posted.names(row) {
		return "", nil
	}
	if posted.ItemID == "" {
		return "", errors.Errorf(ctx, "a record names %q without its card", row)
	}
	return posted.ItemID, nil
}

// damaged returns the error when the unreadable record mentions the row, else nil.
func damaged(ctx context.Context, err error, record []byte, row string) error {
	quoted, _ := json.Marshal(row)
	if strings.Contains(string(record), row) ||
		strings.Contains(string(record), strings.Trim(string(quoted), `"`)) {
		return errors.Wrapf(ctx, err, "damaged record names %q", row)
	}
	return nil
}

// flaggedCard returns the id of the flagged round's card when its plan asked about the row.
// A plan without an id says nothing: it was never posted, or the round removed the id, and
// then the log holds the card.
func flaggedCard(ctx context.Context, plan []byte, itemPath, row string) (string, error) {
	var posted struct {
		Blockers []struct {
			Name   string `json:"name"`
			Action string `json:"action"`
		} `json:"blockers"`
	}
	if err := json.Unmarshal(plan, &posted); err != nil {
		return "", damaged(ctx, err, plan, row)
	}
	for _, asked := range posted.Blockers {
		if asked.Name != row || (asked.Action != "approve" && asked.Action != "decide") {
			continue
		}
		id, err := os.ReadFile(itemPath) // #nosec G304 -- beside a file listed from the state dir.
		if os.IsNotExist(err) {
			return "", nil
		}
		if err != nil {
			return "", errors.Wrapf(ctx, err, "read %s", itemPath)
		}
		return strings.TrimSpace(string(id)), nil
	}
	return "", nil
}
