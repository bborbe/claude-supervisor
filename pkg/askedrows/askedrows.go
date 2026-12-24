// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package askedrows remembers which rows an approval card asked the operator about.
//
// The two approval cards (`waiting-approval-state`, `under-target-state`) each keep one
// state file per topic, replaced by the next card. That is enough to find the last card and
// not enough to know what the operator ever answered: a declined card is forgotten when the
// next one is posted. Each `write` therefore also appends to a log here, and a reader finds
// every card that named a row.
package askedrows

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// logName is the card log inside a state directory. It does not end in `.json`, so nothing
// that lists the per-topic state files reads it as one.
const logName = "cards.jsonl"

// producers are the state directories of the two approval cards.
var producers = []string{"manager-waiting-approval", "manager-under-target"}

// card is one posted card. A per-topic state file carries the same two fields.
type card struct {
	ItemID string   `json:"card_item_id"`
	Rows   []string `json:"row_set"`
}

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
func DefaultDirs() []string {
	var dirs []string
	home, err := statehome.HomeDir()
	for _, producer := range producers {
		dirs = append(dirs, statehome.ServiceStateDir(producer))
		if err == nil && home != "" {
			dirs = append(dirs, filepath.Join(home, ".claude", "state", producer))
		}
	}
	return dirs
}

// Answers tells whether the operator already answered a card that named a row.
type Answers struct {
	Dirs []string
	Poll attentionaskpoll.Config
}

// OperatorAnswered reports whether any card naming the row was answered, declined or
// hidden. Such a row is the operator's: approved by name in the card's own step, or turned
// down. An open card, or one that expired unanswered, says nothing. A card that cannot be
// read is an error, never "not answered".
func (a Answers) OperatorAnswered(ctx context.Context, row string) (bool, error) {
	ids, err := cardsOf(ctx, a.Dirs, row)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		answered, err := attentionaskpoll.Answered(ctx, a.Poll, id)
		if err != nil {
			return false, errors.Wrapf(ctx, err, "read card %s", id)
		}
		if answered {
			return true, nil
		}
	}
	return false, nil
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
		quoted, _ := json.Marshal(row)
		if strings.Contains(string(record), row) ||
			strings.Contains(string(record), strings.Trim(string(quoted), `"`)) {
			return "", errors.Wrapf(ctx, err, "damaged record names %q", row)
		}
		return "", nil
	}
	if !slices.Contains(posted.Rows, row) {
		return "", nil
	}
	return posted.ItemID, nil
}
