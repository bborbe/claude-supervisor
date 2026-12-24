// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package askedrows_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/askedrows"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpoll"
	"github.com/bborbe/claude-supervisor/pkg/undertargetstate"
	"github.com/bborbe/claude-supervisor/pkg/waitingapproval"
)

func TestAskedRows(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "AskedRows Suite")
}

func id(char string) string { return strings.Repeat(char, 32) }

var _ = ginkgo.Describe("rows an approval card asked about", func() {
	const answered = `"answered_at":"2026-12-24T09:00:00Z","answered_client":{"automation":false}`
	var (
		ctx   = context.Background()
		dir   string
		cards map[string]string
		asked askedrows.Answers
	)
	ginkgo.BeforeEach(func() {
		dir, cards = ginkgo.GinkgoT().TempDir(), map[string]string{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, found := cards[filepath.Base(r.URL.Path)]
			if !found {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(body))
		}))
		ginkgo.DeferCleanup(server.Close)
		asked = askedrows.Answers{
			Dirs: []string{filepath.Join(dir, "absent"), dir},
			Poll: attentionaskpoll.Config{StoreURL: server.URL, Timeout: 5 * time.Second},
		}
	})

	ginkgo.DescribeTable("reads the card's state", func(card string, expected bool) {
		cards[id("a")] = card
		gomega.Expect(askedrows.Record(ctx, dir, id("a"), []string{"Row A", "Row B"})).To(gomega.Succeed())
		want := ""
		if expected {
			want = id("a")
		}
		gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.Equal(want))
		gomega.Expect(asked.OperatorAnswered(ctx, "Row")).To(gomega.BeEmpty())
	},
		ginkgo.Entry("open", `{"state":"open"}`, false),
		ginkgo.Entry("expired unanswered", `{"state":"closed"}`, false),
		ginkgo.Entry("answered", `{"state":"answered","answer":{"kind":"option","value":"y"},`+answered+`}`, true),
		ginkgo.Entry("declined", `{"state":"answered","answer":{"kind":"skip"},`+answered+`}`, true),
		ginkgo.Entry("answered by an unknown client",
			`{"state":"answered","answered_at":"2026-12-24T09:00:00Z","answer":{"kind":"option","value":"not now"}}`, true),
		ginkgo.Entry("dismissed on the board", `{"state":"closed","answered_by":"attention-board"}`, true),
		ginkgo.Entry("reopened after a failed delivery",
			`{"state":"open","answered_at":"2026-12-24T09:00:00Z","answer_delivery":"failed_returned"}`, false),
		ginkgo.Entry("hidden", `{"state":"closed","answer":{"kind":"hidden"},`+answered+`}`, true),
	)

	ginkgo.It("remembers a declined card after a newer one was posted", func() {
		cards[id("a")] = `{"state":"answered","answer":{"kind":"skip"},` + answered + `}`
		cards[id("b")] = `{"state":"open"}`
		gomega.Expect(askedrows.Record(ctx, dir, id("a"), []string{"Row A"})).To(gomega.Succeed())
		gomega.Expect(askedrows.Record(ctx, dir, id("b"), []string{"Row A", "Row C"})).To(gomega.Succeed())
		gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.Equal(id("a")))
		gomega.Expect(asked.OperatorAnswered(ctx, "Row C")).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("is told about every card by the step that posted it",
		func(write func(item string, row string) int) {
			cards[id("a")] = `{"state":"answered","answer":{"kind":"skip"},` + answered + `}`
			cards[id("b")] = `{"state":"open"}`
			gomega.Expect(write(id("a"), "Row A")).To(gomega.Equal(0))
			gomega.Expect(write(id("b"), "Row B")).To(gomega.Equal(0))
			gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.Equal(id("a")))
		},
		ginkgo.Entry("waiting-approval-state", func(item, row string) int {
			return waitingapproval.Run(ctx, waitingapproval.Config{StateDir: dir},
				[]string{"write", "--topic", "t", "--item-id", item, "--row", row}, io.Discard, io.Discard)
		}),
		ginkgo.Entry("the flagged batch card", func(item, row string) int {
			return waitingapproval.Run(ctx, waitingapproval.Config{StateDir: dir},
				[]string{"log", "--item-id", item, "--row", row}, io.Discard, io.Discard)
		}),
		ginkgo.Entry("the flagged round's row card", func(item, row string) int {
			stem := filepath.Join(dir, item[:4])
			gomega.Expect(os.WriteFile(stem+".item", []byte(item+"\n"), 0o600)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(stem+".plan.json", []byte(
				`{"row_card":true,"blockers":[{"name":"`+row+`","action":"approve"}]}`), 0o600)).To(gomega.Succeed())
			return 0
		}),
		ginkgo.Entry("under-target-state", func(item, row string) int {
			return undertargetstate.Run([]string{"write", "--topic", "t", "--item-id", item,
				"--row", row, "--startable", row}, io.Discard, io.Discard, dir)
		}),
	)

	ginkgo.It("finds a card posted before the log existed", func() {
		cards[id("a")] = `{"state":"answered","answer":{"kind":"skip"},` + answered + `}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, "some-topic.json"),
			[]byte(`{"card_item_id":"`+id("a")+`","key":"k","row_set":["Row \u003cA\u003e"]}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(asked.OperatorAnswered(ctx, "Row <A>")).To(gomega.Equal(id("a")))
	})

	ginkgo.Context("the flagged round's row card, logged when posted", func() {
		var stem string
		post := func(card string) {
			stem = filepath.Join(dir, "row")
			gomega.Expect(os.WriteFile(stem+".item", []byte(card+"\n"), 0o600)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(stem+".plan.json", []byte(
				`{"row_card":true,"blockers":[{"name":"Row A","action":"approve"}]}`), 0o600)).To(gomega.Succeed())
			gomega.Expect(waitingapproval.Run(ctx, waitingapproval.Config{StateDir: dir},
				[]string{"log", "--item-id", card, "--row", "Row A"}, io.Discard, io.Discard)).To(gomega.Equal(0))
		}
		ginkgo.It("keeps an answer the round could not match, after it removed the files", func() {
			post(id("a"))
			cards[id("a")] = `{"state":"answered","answer":{"kind":"text","value":"wait until Monday"},` + answered + `}`
			gomega.Expect(os.Remove(stem + ".item")).To(gomega.Succeed())
			gomega.Expect(os.Remove(stem + ".plan.json")).To(gomega.Succeed())
			gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.Equal(id("a")))
		})
		ginkgo.It("keeps a dismissal after the next card replaced the files", func() {
			post(id("a"))
			cards[id("a")] = `{"state":"closed","answered_by":"attention-board"}`
			post(id("b"))
			cards[id("b")] = `{"state":"open"}`
			gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.Equal(id("a")))
		})
	})

	ginkgo.It("ignores a flagged plan that asked nothing about the row, or was never posted", func() {
		plan := func(stem, action string) {
			gomega.Expect(os.WriteFile(filepath.Join(dir, stem+".plan.json"), []byte(
				`{"blockers":[{"name":"Row A","action":"`+action+`"}]}`), 0o600)).To(gomega.Succeed())
		}
		plan("one", "open")
		gomega.Expect(os.WriteFile(filepath.Join(dir, "one.item"), []byte(id("a")), 0o600)).To(gomega.Succeed())
		plan("two", "approve")
		gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.BeEmpty())
	})

	ginkgo.It("stops at a record that names the row without its card", func() {
		gomega.Expect(os.WriteFile(filepath.Join(dir, "t.json"),
			[]byte(`{"row_set":["Row A"]}`), 0o600)).To(gomega.Succeed())
		_, err := asked.OperatorAnswered(ctx, "Row A")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("finds a row logged with the criterion it closes", func() {
		cards[id("a")] = `{"state":"answered","answer":{"kind":"skip"},` + answered + `}`
		gomega.Expect(askedrows.Record(ctx, dir, id("a"), []string{"Row A — closes SC1"})).To(gomega.Succeed())
		gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.Equal(id("a")))
		gomega.Expect(asked.OperatorAnswered(ctx, "Row")).To(gomega.BeEmpty())
	})

	ginkgo.It("reads a manager proposal as a question about its goal, not its tasks", func() {
		cards[id("a")] = `{"state":"answered","answer":{"kind":"option","value":"not now"},` + answered + `}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, "goal.json"), []byte(
			`{"goal":"Goal A","card_item_id":"`+id("a")+`","row_set":["Row A"]}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(asked.OperatorAnswered(ctx, "Goal A")).To(gomega.Equal(id("a")))
		gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.BeEmpty())
	})

	ginkgo.It("logs a batch that names one title twice", func() {
		cards[id("a")] = `{"state":"answered","answer":{"kind":"skip"},` + answered + `}`
		gomega.Expect(waitingapproval.Run(ctx, waitingapproval.Config{StateDir: dir},
			[]string{"log", "--item-id", id("a"), "--row", "Row A", "--row", "Row B", "--row", "Row A"},
			io.Discard, io.Discard)).To(gomega.Equal(0))
		gomega.Expect(asked.OperatorAnswered(ctx, "Row A")).To(gomega.Equal(id("a")))
	})

	ginkgo.It("looks where every step keeps its cards", func() {
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "/xdg")
		gomega.Expect(askedrows.DefaultDirs(ctx)).To(gomega.ContainElements(
			"/xdg/claude-supervisor/manager-waiting-approval",
			"/xdg/claude-supervisor/manager-under-target",
			"/xdg/claude-supervisor/manager-propose", "/xdg/flagged-drive"))
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "")
		ginkgo.GinkgoT().Setenv("HOME", "/home/x")
		gomega.Expect(askedrows.DefaultDirs(ctx)).To(gomega.ContainElements(
			"/home/x/.claude/state/flagged-drive", "/home/x/.claude/state/manager-waiting-approval"))
	})

	ginkgo.It("does not read a missing card as unanswered", func() {
		gomega.Expect(askedrows.Record(ctx, dir, id("a"), []string{"Row A"})).To(gomega.Succeed())
		_, err := asked.OperatorAnswered(ctx, "Row A")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("stops at a damaged record that names the row, and only there", func() {
		gomega.Expect(os.WriteFile(filepath.Join(dir, "cards.jsonl"),
			[]byte(`{"card_item_id":"`+id("a")+`","row_set":["Row A"`+"\n"), 0o600)).To(gomega.Succeed())
		_, err := asked.OperatorAnswered(ctx, "Row A")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(asked.OperatorAnswered(ctx, "Row B")).To(gomega.BeEmpty())
	})
})
