// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/flaggedtriage"
)

// reportRow is one row of a check with what happened to it and where it must count.
type reportRow struct {
	row      flaggedtriage.Row
	reading  string
	outcome  string
	want     string
	redLabel string
}

func checkRow(verdict flaggedtriage.Verdict, reason string, live bool) flaggedtriage.Row {
	return flaggedtriage.Row{Verdict: verdict, Reason: reason, SessionLive: live, SessionID: sid, Question: "Q?"}
}

// reportRows is one row for each way a row can end.
func reportRows() []reportRow {
	unread := checkRow(flaggedtriage.CouldNotVerify, "needs reading", false)
	carded := checkRow(flaggedtriage.NeedsOperator, "q", false)
	carded.CardOpen = true
	return []reportRow{
		{checkRow(flaggedtriage.Running, "", true), "", "", "running", ""},
		{checkRow(flaggedtriage.ReasonVerified, "x", false), "", "", "verified", ""},
		{unread, "reason-verified | x |", "", "verified", ""},
		{checkRow(flaggedtriage.ShouldRun, "x", false), "", "opened", "restarted", ""},
		{unread, "should-run | x |", "opened", "restarted", ""},
		{checkRow(flaggedtriage.ShouldRun, "x", false), "", "pending", "not restarted", "NOT-RESTARTED"},
		{checkRow(flaggedtriage.ShouldRun, "x", false), "", "refused", "not restarted", "NOT-RESTARTED"},
		{checkRow(flaggedtriage.ShouldRun, "x", false), "", "failed", "not restarted", "NOT-RESTARTED"},
		{checkRow(flaggedtriage.ShouldRun, "x", false), "", "started", "not restarted", "NOT-RESTARTED"},
		{checkRow(flaggedtriage.ShouldRun, "x", false), "", "", "not restarted", "NOT-RESTARTED"},
		{checkRow(flaggedtriage.ShouldRun, "finished but not closed", true), "", "", "not restarted", "NOT-RESTARTED"},
		{carded, "", "", "needs you", ""},
		{checkRow(flaggedtriage.NeedsOperator, "q", false), "", "", "needs you", "UNCARDED"},
		{unread, "needs-operator | x | Q?", "", "needs you", "UNCARDED"},
		{checkRow(flaggedtriage.CouldNotVerify, "probe failed", false), "", "", "unverified", "UNVERIFIED"},
		{unread, "could-not-verify | x |", "", "unverified", "UNVERIFIED"},
		{unread, "", "", "unverified", "UNVERIFIED"},
	}
}

// tally runs `report` over rows.
func tally(w *world, rows []reportRow, args ...string) (int, string, string) {
	dir := ginkgo.GinkgoT().TempDir()
	check := flaggedtriage.Report{CheckedAt: now}
	var readings, outcomes strings.Builder
	for i, r := range rows {
		r.row.Number, r.row.Vault, r.row.Kind, r.row.Name = i+1, "v", "task", fmt.Sprintf("Row %d", i+1)
		check.Rows = append(check.Rows, r.row)
		if r.reading != "" {
			_, _ = fmt.Fprintf(&readings, "%d | %s\n", i+1, r.reading)
		}
		if r.outcome != "" {
			_, _ = fmt.Fprintf(&outcomes, "{\"row\":%d,\"checked_at\":\"2026-12-23T12:00:00Z\",\"page\":\"v/task/Row %d\",\"result\":%q,\"detail\":\"d\"}\n",
				i+1, i+1, r.outcome)
		}
	}
	check.Census = flaggedtriage.Census{Flagged: len(rows) + 1, Unflagged: 9, FlagOff: make([]flaggedtriage.FlagOff, 1)}
	raw, err := json.Marshal(check)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	argv := []string{"report"}
	for name, text := range map[string]string{"check": string(raw), "readings": readings.String(), "outcomes": outcomes.String()} {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte(text), 0o600)).To(gomega.Succeed())
		argv = append(argv, "--"+name, path)
	}
	var out, errOut bytes.Buffer
	code := flaggedtriage.Run(context.Background(), append(argv, args...), &out, &errOut, w.deps())
	return code, out.String(), errOut.String()
}

var _ = ginkgo.Describe("report", func() {
	ginkgo.It("counts one row of each kind in its own class, and only red ones are red", func() {
		for _, r := range reportRows() {
			code, out, errOut := tally(&world{}, []reportRow{r})
			what := fmt.Sprintf("%+v: %s%s", r, out, errOut)
			gomega.Expect(out).To(gomega.ContainSubstring("· "+r.want+" 1"), what)
			gomega.Expect(out).To(gomega.HavePrefix("flagged 1 · "), what)
			if r.redLabel == "" {
				gomega.Expect(code).To(gomega.Equal(0), what)
				gomega.Expect(strings.Count(out, "\n")).To(gomega.Equal(2), what)
			} else {
				gomega.Expect(code).To(gomega.Equal(5), what)
				gomega.Expect(out).To(gomega.ContainSubstring("\n"+r.redLabel+" — Row 1: "), what)
			}
		}
	})
	ginkgo.It("adds up over all of them", func() {
		code, out, _ := tally(&world{}, reportRows())
		gomega.Expect(code).To(gomega.Equal(5))
		gomega.Expect(strings.Split(out, "\n")[:2]).To(gomega.Equal([]string{
			"flagged 17 · running 1 · verified 2 · restarted 2 · needs you 3 (uncarded 2) · not restarted 6 · unverified 3",
			"flag off 1 · unflagged 9",
		}))
		gomega.Expect(out).To(gomega.ContainSubstring("Row 11: finished but not closed · live, handled by the session sweep"))
		gomega.Expect(out).To(gomega.ContainSubstring("Row 17: not read"))
	})
	ginkgo.It("refuses a reading whose reason holds a pipe", func() {
		rows := []reportRow{{checkRow(flaggedtriage.CouldNotVerify, "needs reading", false),
			"should-run | a | b |", "", "unverified", "UNVERIFIED"}}
		code, _, errOut := tally(&world{}, rows)
		gomega.Expect(code).NotTo(gomega.Equal(0))
		gomega.Expect(errOut).To(gomega.ContainSubstring("a | in the line"))
	})
	ginkgo.It("restarts nothing on a dry run", func() {
		code, out, _ := tally(&world{}, reportRows()[3:4], "--dry-run")
		gomega.Expect(code).To(gomega.Equal(5))
		gomega.Expect(out).To(gomega.ContainSubstring("not restarted 1"))
		gomega.Expect(out).To(gomega.ContainSubstring("dry run"))
	})
	ginkgo.It("finds the card posted after the check", func() {
		asks := reportRows()[12:13]
		code, _, _ := tally(&world{openCards: []map[string]any{openCard()}}, asks)
		gomega.Expect(code).To(gomega.Equal(0))
		code, out, _ := tally(&world{openErr: errDown}, asks)
		gomega.Expect(code).To(gomega.Equal(5))
		gomega.Expect(out).To(gomega.ContainSubstring("open cards could not be read"))
		asks[0].row.SessionID = ""
		code, _, _ = tally(&world{openCards: []map[string]any{openCard()}}, asks)
		gomega.Expect(code).To(gomega.Equal(5), "a card of another session")
		card := openCard()
		card["payload"] = "Row 1: go on?"
		code, _, _ = tally(&world{openCards: []map[string]any{card}}, asks)
		gomega.Expect(code).To(gomega.Equal(5), "a card that only mentions the title")
		w := one(pkg.VaultWaitPage{})
		w.rows[0]["name"], w.rows[0]["session_id"], w.rows[0]["flag_set_by"] = "Row 1", "", "agent"
		page := w.pages["task:T"]
		page.SessionID = ""
		w.pages["task:Row 1"] = page
		card["dedup_key"] = only(w).CardKey
		gomega.Expect(card["dedup_key"]).To(gomega.HavePrefix("flagged-triage:"))
		code, _, _ = tally(&world{openCards: []map[string]any{card}}, asks)
		gomega.Expect(code).To(gomega.Equal(0))
	})
	ginkgo.DescribeTable("refuses the files of another check",
		func(outcomes string, readingsAge time.Duration, want string) {
			dir := ginkgo.GinkgoT().TempDir()
			write := func(name, text string) string {
				path := filepath.Join(dir, name)
				gomega.Expect(os.WriteFile(path, []byte(text), 0o600)).To(gomega.Succeed())
				return path
			}
			unread := checkRow(flaggedtriage.CouldNotVerify, "needs reading", false)
			unread.Number, unread.Vault, unread.Kind, unread.Name = 1, "v", "task", "A"
			raw, err := json.Marshal(flaggedtriage.Report{CheckedAt: now, Rows: []flaggedtriage.Row{unread},
				Census: flaggedtriage.Census{Flagged: 1}})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			readings := write("readings", "1 | should-run | x |")
			gomega.Expect(os.Chtimes(readings, now.Add(-readingsAge), now.Add(-readingsAge))).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := flaggedtriage.Run(context.Background(), []string{"report", "--check", write("check", string(raw)),
				"--readings", readings, "--outcomes", write("outcomes", outcomes)}, &out, &errOut, (&world{}).deps())
			if want == "" {
				gomega.Expect(code).To(gomega.Equal(0), errOut.String())
				return
			}
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring(want))
		},
		ginkgo.Entry("its own", `{"row":1,"checked_at":"2026-12-23T12:00:00Z","page":"v/task/A","result":"opened"}`, -time.Minute, ""),
		ginkgo.Entry("another time", `{"row":1,"checked_at":"2026-12-23T11:00:00Z","page":"v/task/A","result":"opened"}`, -time.Minute, "another check"),
		ginkgo.Entry("another page", `{"row":1,"checked_at":"2026-12-23T12:00:00Z","page":"v/task/B","result":"opened"}`, -time.Minute, "another check"),
		ginkgo.Entry("older readings", "", time.Minute, "older than the check"),
	)
	ginkgo.It("refuses a check that lost a row", func() {
		dir := ginkgo.GinkgoT().TempDir()
		raw, err := json.Marshal(flaggedtriage.Report{CheckedAt: now, Census: flaggedtriage.Census{Flagged: 2}})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		path := filepath.Join(dir, "check")
		gomega.Expect(os.WriteFile(path, raw, 0o600)).To(gomega.Succeed())
		var out, errOut bytes.Buffer
		code := flaggedtriage.Run(context.Background(), []string{"report", "--check", path}, &out, &errOut, (&world{}).deps())
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("lost rows"))
	})
	ginkgo.It("numbers the check's rows in the order it prints them", func() {
		w := parked("Jana signs")
		w.rows = append(w.rows, row("goal", "G", "operator", "deferred"))
		w.pages["goal:G"] = one(pkg.VaultWaitPage{DeferDate: past}).pages["task:T"]
		for i, got := range triage(w).Rows {
			gomega.Expect(got.Number).To(gomega.Equal(i + 1))
			gomega.Expect(got.PageHash).NotTo(gomega.BeEmpty())
		}
	})
})
