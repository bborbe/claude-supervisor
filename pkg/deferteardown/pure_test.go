// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package deferteardown_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/deferteardown"
)

func TestDeferTeardown(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "defer-teardown helpers")
}

var _ = ginkgo.Describe("the defer helpers", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			ResolveTime []struct {
				In  string  `json:"in"`
				Out *string `json:"out"`
				Err *string `json:"err"`
			} `json:"resolve_time"`
			SectionLinks []struct {
				Lines []string `json:"lines"`
				Out   []string `json:"out"`
			} `json:"section_links"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.ResolveTime).NotTo(gomega.BeEmpty())

		now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
		// ⚠️ Assert the spread first — a fixture where every expectation is empty would pass
		// against a port that returns nothing.
		spread := map[string]struct{}{}
		for _, c := range fixture.ResolveTime {
			value, reason := deferteardown.ResolveTime(c.In, now)
			wantValue, wantReason := "", ""
			if c.Out != nil {
				wantValue = *c.Out
			}
			if c.Err != nil {
				wantReason = *c.Err
			}
			spread[wantValue+"|"+wantReason] = struct{}{}
			gomega.Expect(value).To(gomega.Equal(wantValue), "resolve_time(%q)", c.In)
			gomega.Expect(reason).To(gomega.Equal(wantReason), "resolve_time(%q)", c.In)
		}
		gomega.Expect(len(spread)).To(gomega.BeNumerically(">", 1), "the fixture must not be constant")

		for _, c := range fixture.SectionLinks {
			got := deferteardown.SectionLinks(strings.Join(c.Lines, "\n"), "## Tasks")
			if len(c.Out) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "section_links(%v)", c.Lines)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "section_links(%v)", c.Lines)
		}
	})

	ginkgo.It("refuses a time already past rather than rolling to tomorrow", func() {
		now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
		value, reason := deferteardown.ResolveTime("18:00", now)
		gomega.Expect(value).To(gomega.BeEmpty())
		gomega.Expect(reason).To(gomega.ContainSubstring("has already passed"))
		gomega.Expect(reason).To(gomega.ContainSubstring("never rolled to tomorrow silently"))

		value, reason = deferteardown.ResolveTime("19:00", now)
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(value).To(gomega.Equal("2026-12-13T19:00:00+00:00"))
	})

	ginkgo.It("keeps a ### subheading inside the section", func() {
		body := "## Tasks\n- [[A]]\n### sub\n- [[D]]\n## Other\n- [[X]]\n"
		gomega.Expect(deferteardown.SectionLinks(body, "## Tasks")).To(gomega.Equal([]string{"A", "D"}))
	})
})

var _ = ginkgo.Describe("the liveness verdict", func() {
	ginkgo.It("reads the verdict from stderr as well as stdout", func() {
		live, known := deferteardown.LivenessWord("LIVE\n", "")
		gomega.Expect(live).To(gomega.BeTrue())
		gomega.Expect(known).To(gomega.BeTrue())

		// ⚠️ ABSENT goes to STDERR. Reading stdout alone would call this unknown and block the
		// whole tree — a silent no-teardown that looks like caution.
		live, known = deferteardown.LivenessWord("", "ABSENT no such session\n")
		gomega.Expect(live).To(gomega.BeFalse())
		gomega.Expect(known).To(gomega.BeTrue(), "a dead session must be known dead")
	})

	ginkgo.It("reports unknown for anything it cannot classify", func() {
		for _, pair := range [][2]string{
			{"", ""}, {"", "AMBIGUOUS two matches"}, {"UNKNOWN", ""}, {"garbage", "noise"},
		} {
			live, known := deferteardown.LivenessWord(pair[0], pair[1])
			gomega.Expect(live).To(gomega.BeFalse(), "%v", pair)
			gomega.Expect(known).To(gomega.BeFalse(), "%v", pair)
		}
	})

	ginkgo.It("prefers stdout over stderr when both carry text", func() {
		live, known := deferteardown.LivenessWord("LIVE", "ABSENT")
		gomega.Expect(live).To(gomega.BeTrue(), "stdout wins")
		gomega.Expect(known).To(gomega.BeTrue())
	})
})

var _ = ginkgo.Describe("the close plan", func() {
	rows := []rebaseRow{
		{Kind: "topic-manager", SessionID: "t1"},
		{Kind: "worker", SessionID: "w1"},
		{Kind: "goal-manager", SessionID: "g1"},
		{Kind: "worker", SessionID: "w2"},
	}

	ginkgo.It("orders workers first, then goal, then topic", func() {
		got := deferteardown.Plan(toRows(rows), nil, "")
		gomega.Expect(got).To(gomega.HaveLen(4))
		gomega.Expect(got[0].Kind).To(gomega.Equal("worker"))
		gomega.Expect(got[1].Kind).To(gomega.Equal("worker"))
		gomega.Expect(got[2].Kind).To(gomega.Equal("goal-manager"))
		gomega.Expect(got[3].Kind).To(gomega.Equal("topic-manager"))
	})

	ginkgo.It("skips only a KNOWN-dead session and never the caller", func() {
		got := deferteardown.Plan(toRows(rows), map[string]bool{"w1": false}, "t1")
		gomega.Expect(got).To(gomega.HaveLen(2), "w1 is known dead, t1 is the caller")
		for _, row := range got {
			gomega.Expect(row.SessionID).NotTo(gomega.Equal("w1"))
			gomega.Expect(row.SessionID).NotTo(gomega.Equal("t1"))
		}
		// An unknown-liveness row is INCLUDED: "could not tell" is not "dead".
		got = deferteardown.Plan(toRows(rows), map[string]bool{"w1": true}, "")
		gomega.Expect(got).To(gomega.HaveLen(4))
	})
})

// rebaseRow and toRows keep the spec's table readable.
type rebaseRow = deferteardown.Row

func toRows(rows []rebaseRow) []deferteardown.Row { return rows }

var _ = ginkgo.Describe("the subject tree", func() {
	// A topic with two goals; one task belongs to BOTH, so it has two parents.
	pages := fakePages{docs: map[string]fakeDoc{
		"topic:T":     {sessionID: "t1", status: "in_progress", body: "## Goals\n- [[G1]]\n- [[G2]]\n"},
		"goal:G1":     {sessionID: "g1", status: "in_progress", body: "# Tasks\n- [[Shared]]\n- [[Only1]]\n"},
		"goal:G2":     {sessionID: "g2", status: "in_progress", body: "# Tasks\n- [[Shared]]\n"},
		"task:Shared": {sessionID: "s1", status: "in_progress", body: "body\n"},
		"task:Only1":  {sessionID: "s2", status: "completed", body: "body\n"},
	}}

	ginkgo.It("walks the topic tree and dedupes by session", func() {
		got := deferteardown.BuildTree("topic", "T", pages)
		// t1, g1, g2, s1 — Only1 is completed and s2 never enters.
		gomega.Expect(got).To(gomega.HaveLen(4))
		seen := map[string]string{}
		for _, node := range got {
			seen[node.SessionID] = node.Tier
		}
		gomega.Expect(seen["t1"]).To(gomega.Equal("topic-manager"))
		gomega.Expect(seen["g1"]).To(gomega.Equal("goal-manager"))
		gomega.Expect(seen["s1"]).To(gomega.Equal("worker"))
		gomega.Expect(seen).NotTo(gomega.HaveKey("s2"), "a completed page is not in the tree")
	})

	ginkgo.It("gives a shared task BOTH parents", func() {
		got := deferteardown.BuildTree("topic", "T", pages)
		for _, node := range got {
			if node.SessionID != "s1" {
				continue
			}
			gomega.Expect(node.ParentGoals).To(gomega.HaveKey("G1"))
			gomega.Expect(node.ParentGoals).To(gomega.HaveKey("G2"),
				"a worker under two goals blocks every manager above it, not just the first")
			return
		}
		ginkgo.Fail("the shared task is missing from the tree")
	})
})

var _ = ginkgo.Describe("the frontmatter topic membership", func() {
	pages := fakePages{
		docs: map[string]fakeDoc{
			"topic:T": {sessionID: "t1", status: "in_progress", body: "## Goals\n- [[G2]]\n"},
			"goal:G1": {sessionID: "g1", status: "in_progress", topics: "[[T]]", body: "# Tasks\n- [[T1]]\n"},
			"goal:G2": {sessionID: "g2", status: "in_progress", topics: "[[T]]", body: "# Tasks\n"},
			"goal:G3": {sessionID: "g3", status: "in_progress", topics: "[[Other]]", body: "# Tasks\n"},
			"task:T1": {sessionID: "s1", status: "in_progress", body: "body\n"},
		},
		names: map[string][]string{"goal": {"G1", "G2", "G3"}},
	}

	ginkgo.It("finds a goal tagged only through frontmatter topics:", func() {
		got := deferteardown.BuildTree("topic", "T", pages)
		seen := map[string]string{}
		for _, node := range got {
			seen[node.SessionID] = node.Tier
		}
		gomega.Expect(seen).To(gomega.HaveKey("g1"),
			"a goal whose frontmatter topics: names the topic is a member, even when ## Goals omits it")
		gomega.Expect(seen).To(gomega.HaveKey("s1"), "and its tasks come with it")
		gomega.Expect(seen).NotTo(gomega.HaveKey("g3"), "a goal tagged to another topic is not a member")
	})

	ginkgo.It("lists a goal found both ways exactly once", func() {
		got := deferteardown.BuildTree("topic", "T", pages)
		count := 0
		for _, node := range got {
			if node.SessionID == "g2" {
				count++
			}
		}
		gomega.Expect(count).To(gomega.Equal(1),
			"a goal listed under ## Goals and tagged in frontmatter is one node")
	})

	ginkgo.It("matches a topics: value to the topic it names", func() {
		gomega.Expect(deferteardown.NamesTopic(pages.docs["goal:G1"].topics, "T")).To(gomega.BeTrue())
		gomega.Expect(deferteardown.NamesTopic(pages.docs["goal:G1"].topics, "Other")).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("the teardown", func() {
	rows := []deferteardown.Row{
		{Kind: "topic-manager", Page: "T", SessionID: "t1"},
		{Kind: "goal-manager", Page: "G", SessionID: "g1"},
		{Kind: "worker", Page: "W", SessionID: "w1", ParentGoals: map[string]bool{"G": true}},
	}

	ginkgo.It("blocks a manager whose worker stayed up", func() {
		live := map[string]bool{"t1": true, "g1": true, "w1": true}
		closer := func(sid string, _ bool) (string, string) {
			if sid == "w1" {
				return "error", "could not close"
			}
			return "closed", "ok"
		}
		got := deferteardown.Teardown(rows, live, "", nil, false, closer)
		bySID := map[string]deferteardown.Result{}
		for _, r := range got {
			bySID[r.SessionID] = r
		}
		gomega.Expect(bySID["w1"].Verdict).To(gomega.Equal("error"))
		gomega.Expect(bySID["g1"].Verdict).To(gomega.Equal("blocked-below"),
			"a worker beneath it stayed up")
		gomega.Expect(bySID["t1"].Verdict).To(gomega.Equal("blocked-below"),
			"anything beneath it stayed up")
	})

	ginkgo.It("never closes on unknown liveness", func() {
		called := false
		closer := func(string, bool) (string, string) { called = true; return "closed", "ok" }
		got := deferteardown.Teardown(rows, map[string]bool{}, "", nil, false, closer)
		gomega.Expect(called).To(gomega.BeFalse(), "an unanswered oracle must not trigger a close")
		for _, r := range got {
			// The WORKER is liveness-unknown; the managers above it are blocked-below, because
			// an unknown worker is not a closed one.
			want := "blocked-below"
			if r.Tier == "worker" {
				want = "liveness-unknown"
			}
			gomega.Expect(r.Verdict).To(gomega.Equal(want), "%s (%s)", r.SessionID, r.Tier)
		}
	})

	ginkgo.It("closes the whole tree when every close succeeds", func() {
		live := map[string]bool{"t1": true, "g1": true, "w1": true}
		closer := func(string, bool) (string, string) { return "closed", "ok" }
		got := deferteardown.Teardown(rows, live, "", nil, false, closer)
		for _, r := range got {
			gomega.Expect(r.Verdict).To(gomega.Equal("closed"), "%s", r.SessionID)
		}
	})

	ginkgo.It("closes workers before managers, managers before the topic", func() {
		live := map[string]bool{"t1": true, "g1": true, "w1": true}
		var order []string
		closer := func(sid string, _ bool) (string, string) {
			order = append(order, sid)
			return "closed", "ok"
		}
		_ = deferteardown.Teardown(rows, live, "", nil, false, closer)
		gomega.Expect(order).To(gomega.Equal([]string{"w1", "g1", "t1"}),
			"closing a manager before its workers would strand them")
	})

	ginkgo.It("keeps a shared row up and still closes the managers above it", func() {
		live := map[string]bool{"t1": true, "g1": true, "w1": true}
		closer := func(string, bool) (string, string) { return "closed", "ok" }
		got := deferteardown.Teardown(rows, live, "", map[string]bool{"W": true}, false, closer)
		bySID := map[string]deferteardown.Result{}
		for _, r := range got {
			bySID[r.SessionID] = r
		}
		gomega.Expect(bySID["w1"].Verdict).To(gomega.Equal(string(deferteardown.KeptVerdict)),
			"a row shared with an active parent outside this park stays up")
		gomega.Expect(bySID["g1"].Verdict).To(gomega.Equal("closed"),
			"a kept worker must not block the manager above it")
		gomega.Expect(bySID["t1"].Verdict).To(gomega.Equal("closed"))
		gomega.Expect(deferteardown.Settled(string(deferteardown.KeptVerdict))).To(gomega.BeTrue(),
			"a deliberate keep is not a blocking result")
	})
})

var _ = ginkgo.Describe("the close verdict", func() {
	ginkgo.It("keeps unanchored-closed apart from an ordinary close", func() {
		v, d := deferteardown.ClassifyClose("unanchored-closed s1\n", "", 0, false)
		gomega.Expect(v).To(gomega.Equal("unanchored-closed"))
		gomega.Expect(d).To(gomega.Equal("unanchored-closed s1"))

		v, _ = deferteardown.ClassifyClose("closed s1\n", "", 0, false)
		gomega.Expect(v).To(gomega.Equal("closed"))
		v, _ = deferteardown.ClassifyClose("closed s1\n", "", 0, true)
		gomega.Expect(v).To(gomega.Equal("would-close"), "a dry run never reports closed")
	})

	ginkgo.It("reads the detail from stderr when stdout is empty", func() {
		v, d := deferteardown.ClassifyClose("", "task-not-terminal s1\nmore\n", 1, false)
		gomega.Expect(v).To(gomega.Equal("task-not-terminal"))
		gomega.Expect(d).To(gomega.Equal("task-not-terminal s1"), "first line only")

		v, d = deferteardown.ClassifyClose("", "", 2, false)
		gomega.Expect(v).To(gomega.Equal("error"))
		gomega.Expect(d).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("the entry point", func() {
	deps := func(out *bytes.Buffer) deferteardown.MainDeps {
		return deferteardown.MainDeps{
			Stdout: out, Stderr: &bytes.Buffer{},
			Env: func(string) string { return "" },
			Now: func() time.Time { return time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC) },
		}
	}

	ginkgo.It("resolves a future bare time and refuses a past one", func() {
		var out bytes.Buffer
		gomega.Expect(deferteardown.Main([]string{"time", "19:00"}, deps(&out))).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("2026-12-13T19:00:00+00:00"))

		out.Reset()
		gomega.Expect(deferteardown.Main([]string{"time", "18:00"}, deps(&out))).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.HavePrefix("past-time\t"))
	})

	ginkgo.It("reports a missing session rather than resolving nothing", func() {
		var out bytes.Buffer
		gomega.Expect(deferteardown.Main([]string{"subject", "--vault-root", "/v"}, deps(&out))).To(
			gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.HavePrefix("no-session\t"))
	})

	ginkgo.It("fails closed when the page reader reports a read error", func() {
		var out, errOut bytes.Buffer
		d := deps(&out)
		d.Stderr = &errOut
		d.Pages = func(string) deferteardown.PageReader {
			return failingPages{err: errors.New("vault-api unavailable")}
		}
		code := deferteardown.Main(
			[]string{"close", "--branch", "goal", "--subject", "G", "--vault-root", "/v"}, d,
		)
		gomega.Expect(code).To(gomega.Equal(2),
			"a failed read must not read as an empty tree and report all closed")
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("vault-api unavailable"))
		gomega.Expect(out.String()).NotTo(gomega.ContainSubstring("all closed"))
	})
})

var _ = ginkgo.Describe("the subject resolver", func() {
	pages := fakePages{tasks: []deferteardown.SessionTask{
		{Name: "A", SessionID: "s1", Status: "in_progress"},
		{Name: "B", SessionID: "s1", Status: "completed"},
		{Name: "C", SessionID: "s2", Status: "in_progress"},
		{Name: "D", SessionID: "s1", Status: "in_progress"},
	}}

	ginkgo.It("prefers a manager registration over the vault scan", func() {
		reg := func(string) map[string]any {
			return map[string]any{"branch": "topic", "subject": "T"}
		}
		gomega.Expect(deferteardown.ResolveSubject("s1", reg, pages)).To(
			gomega.Equal([]string{"topic", "T", "manager registration"}))
	})

	ginkgo.It("returns nil when two tasks are anchored, never the first", func() {
		// s1 owns A (in_progress) and D (in_progress); B is completed and must not count.
		gomega.Expect(deferteardown.ResolveSubject("s1", nil, pages)).To(
			gomega.BeNil(), "two hits is ambiguous, not a guess")
	})

	ginkgo.It("finds the single anchored task", func() {
		gomega.Expect(deferteardown.ResolveSubject("s2", nil, pages)).To(
			gomega.Equal([]string{"task", "C", "anchored task"}))
	})
})

// fakeDoc is one page's session id, status, topics value and body.
type fakeDoc struct {
	sessionID string
	status    string
	topics    string
	body      string
}

// fakePages is an in-memory PageReader for the tree and resolver specs.
type fakePages struct {
	docs  map[string]fakeDoc
	names map[string][]string
	tasks []deferteardown.SessionTask
}

func (f fakePages) Page(kind, name string) (deferteardown.PageInfo, bool) {
	doc, ok := f.docs[kind+":"+name]
	if !ok {
		return deferteardown.PageInfo{}, false
	}
	return deferteardown.PageInfo{
		SessionID: doc.sessionID,
		Status:    doc.status,
		Topics:    doc.topics,
		Body:      doc.body,
	}, true
}

func (f fakePages) PageNames(kind string) []string {
	return f.names[kind]
}

func (f fakePages) SessionTasks() []deferteardown.SessionTask {
	return f.tasks
}

// failingPages is a PageReader whose Err reports a read failure.
type failingPages struct{ err error }

func (f failingPages) Page(string, string) (deferteardown.PageInfo, bool) {
	return deferteardown.PageInfo{}, false
}

func (f failingPages) PageNames(string) []string { return nil }

func (f failingPages) SessionTasks() []deferteardown.SessionTask { return nil }

func (f failingPages) Err() error { return f.err }
