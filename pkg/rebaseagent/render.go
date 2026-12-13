// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"fmt"
	"strings"
)

// Row is one line of the sweep's report.
type Row struct {
	Repo       string
	PR         any
	Branch     string
	Verdict    string
	Reason     string
	Behind     any
	PushLine   string
	BoardItem  string
	BoardError string
}

// VerdictPush is the one verdict that produces a push line.
const VerdictPush = "PUSH"

// Render is the sweep's table.
//
// ⚠️ **Every row is printed, including the refused and the failed ones.** A summary line alone
// is the shape a build that never examined a repo would also produce, so the rows are the report
// and the counts are the footer.
func Render(rows []Row) string {
	if len(rows) == 0 {
		return "no open PR is behind master — nothing to rebase"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("%-32s %5s %6s  %-8s %s\n", "REPO", "PR", "BEHIND", "VERDICT", "BRANCH"))
	for _, row := range rows {
		behind := row.Behind
		if behind == nil {
			behind = "-"
		}
		b.WriteString(fmt.Sprintf("%-32s %5v %6v  %-8s %s\n",
			row.Repo, row.PR, behind, row.Verdict, row.Branch))
		if row.Reason != "" {
			b.WriteString(fmt.Sprintf("%-32s %5s %6s  %-8s └─ %s\n", "", "", "", "", row.Reason))
		}
		if row.PushLine != "" {
			b.WriteString(fmt.Sprintf("%-32s %5s %6s  %-8s └─ %s\n", "", "", "", "", row.PushLine))
		}
		if row.BoardItem != "" {
			b.WriteString(fmt.Sprintf("%-32s %5s %6s  %-8s └─ board: %s\n", "", "", "", "", row.BoardItem))
		}
		if row.BoardError != "" {
			b.WriteString(fmt.Sprintf("%-32s %5s %6s  %-8s └─ board: %s\n", "", "", "", "", row.BoardError))
		}
	}
	pushes, refused := 0, 0
	for _, row := range rows {
		if row.Verdict == VerdictPush {
			pushes++
			continue
		}
		refused++
	}
	b.WriteString("\n")
	b.WriteString(fmt.Sprintf(
		"%d push line(s), %d refused/failed. "+
			"No push was executed by this agent — every line is the operator's.",
		pushes, refused))
	return b.String()
}
