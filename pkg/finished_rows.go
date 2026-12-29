// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"

	"github.com/bborbe/errors"
)

// FinishedRow is one live session with at least one `completed` or `aborted` page.
type FinishedRow struct {
	Kind      string
	Vault     string
	Name      string
	SessionID string
	// Status is the finished page's status.
	Status string
	// OpenPage names a page of the same session that is not finished, empty when
	// every page is. A session with one still has work and must not be closed.
	OpenPage string
}

// FinishedRowSource answers the live sessions whose page is finished.
type FinishedRowSource interface {
	FinishedRows(ctx context.Context) ([]FinishedRow, error)
}

// FinishedRows implements FinishedRowSource: one row per live session.
//
// A session recorded on several finished pages is named by the widest one (topic,
// then goal, then task), because that kind decides whether the close counts its
// live workers. An unreadable liveness source is an error, never an empty answer.
func (s VaultAPIFlaggedRowsSource) FinishedRows(ctx context.Context) ([]FinishedRow, error) {
	allByKind, err := s.allRows(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read page index")
	}
	liveByID, _, verdictErr, err := s.liveVerdictIndex(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read liveness")
	}
	if verdictErr != nil {
		return nil, errors.Wrap(ctx, verdictErr, "liveness verdicts")
	}
	return finishedRowsFrom(allByKind, liveByID), nil
}

func finishedRowsFrom(
	allByKind map[string][]IndexRow, liveByID map[string]LivenessState,
) []FinishedRow {
	openPages := map[string]string{}
	finished := map[string]int{}
	rows := make([]FinishedRow, 0)
	for _, kind := range kindDirs {
		for _, item := range allByKind[kind.Kind] {
			id := strings.TrimSpace(item.SessionID)
			if id == "" || liveByID[id] != LivenessLive {
				continue
			}
			if !terminalTaskStatus(item.Status) {
				openPages[id] = kind.Kind + " " + item.Title
				continue
			}
			row := FinishedRow{
				Kind: kind.Kind, Vault: item.Vault, Name: item.Title,
				SessionID: id, Status: item.Status,
			}
			index, seen := finished[id]
			if !seen {
				finished[id] = len(rows)
				rows = append(rows, row)
				continue
			}
			if kindWidth(row.Kind) > kindWidth(rows[index].Kind) {
				rows[index] = row
			}
		}
	}
	for i := range rows {
		rows[i].OpenPage = openPages[rows[i].SessionID]
	}
	return rows
}

func kindWidth(kind string) int {
	switch kind {
	case "topic":
		return 2
	case "goal":
		return 1
	default:
		return 0
	}
}
