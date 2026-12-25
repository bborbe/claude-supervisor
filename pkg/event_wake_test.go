// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

const (
	wakeSession = "11111111-aaaa-4bbb-8ccc-000000000001"
	wakeTask    = "Parked Task"
	wakeVault   = "private-personal"
	wakeSHA     = "5c6d5d590ccaad488ae3613dd938e26d9dd89d5a"
)

// wakePage is one task page of the fixture vault.
type wakePage struct{ status, deferDate, session string }

// wakeWorld is a park-event store, a vault and a GitHub an EventWakeJob runs
// against. Its clock moves only when a spec moves it.
type wakeWorld struct {
	dir      string
	now      time.Time
	deps     *parkevent.Deps
	pages    map[string]*wakePage
	setError map[string]error
	live     string

	github    func(args []string) ([]byte, error)
	ghCalls   [][]string
	holdState HoldState
	resumed   []string
	resumeErr error
	lines     []string
	cleared   []string
	job       *EventWakeJob
}

func newWakeWorld() *wakeWorld {
	w := &wakeWorld{
		dir:      ginkgo.GinkgoT().TempDir(),
		now:      time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC),
		pages:    map[string]*wakePage{wakeTask: {status: "in_progress", session: wakeSession}},
		setError: map[string]error{},
		live:     ParkLiveNo,
		github:   func([]string) ([]byte, error) { return nil, stderrors.New("unexpected gh call") },
	}
	w.deps = &parkevent.Deps{
		Now:      func() time.Time { return w.now },
		Store:    &parkevent.Store{Dir: filepath.Join(w.dir, "store")},
		Liveness: func(context.Context, string) string { return w.live },
		VaultCLI: w.vaultCLI,
	}
	vaultName := func(context.Context, string) (string, error) { return wakeVault, nil }
	runner := parkevent.ScriptRunner(w.deps)
	w.job = &EventWakeJob{
		Deps:       w.deps,
		Runner:     w,
		VaultName:  vaultName,
		Hold:       func(context.Context, string) (HoldState, error) { return w.holdState, nil },
		ClearChurn: func(_ context.Context, keys []string) { w.cleared = append(w.cleared, keys...) },
		Due: &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return nil, stderrors.New("the event wake must use its own population")
			},
			Repark: NewParkEventRepark(runner, func() string {
				return parkevent.Iso(w.now.Add(15 * time.Minute))
			}, vaultName),
			Resume: func(_ context.Context, task string) error {
				if w.resumeErr != nil {
					return w.resumeErr
				}
				w.resumed = append(w.resumed, task)
				return nil
			},
		},
		Logf: func(line string) { w.lines = append(w.lines, line) },
	}
	return w
}

// Run is the fake `gh`.
func (w *wakeWorld) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	gomega.Expect(name).To(gomega.Equal("gh"))
	w.ghCalls = append(w.ghCalls, args)
	return w.github(args)
}

func (w *wakeWorld) vaultCLI(_ context.Context, args ...string) (string, string, int, error) {
	page, ok := w.pages[args[2]]
	if !ok {
		return "", "task not found", 1, nil
	}
	if args[1] == "set" {
		if err := w.setError[args[2]]; err != nil {
			return "", "", -1, err
		}
		if args[3] == "defer_date" {
			page.deferDate = args[4]
		}
		return "", "", 0, nil
	}
	file := filepath.Join(w.dir, args[2]+".md")
	if _, err := os.Stat(file); err != nil {
		gomega.Expect(os.WriteFile(file, []byte("# Progress\n"), 0o600)).To(gomega.Succeed())
	}
	out, err := json.Marshal(map[string]string{
		"name": args[2], "vault": wakeVault, "status": page.status, "defer_date": page.deferDate,
		"claude_session_id": page.session, "file_path": file,
	})
	return string(out), "", 0, err
}

// park registers a watch for task through the real CLI, due in eight hours.
func (w *wakeWorld) park(task string, event string, extra ...string) {
	var stdout, stderr bytes.Buffer
	args := append([]string{
		"register", "--task", task, "--event", event, "--session", w.pages[task].session,
		"--recheck", parkevent.Iso(w.now.Add(8 * time.Hour)), "--vault", wakeVault,
	}, extra...)
	code := parkevent.RunCLI(context.Background(), w.deps, args, &stdout, &stderr)
	gomega.Expect(code).To(gomega.Equal(parkevent.ExitOK), stderr.String())
}

func (w *wakeWorld) watch() *parkevent.Watch {
	records, corrupt := w.deps.Store.All()
	gomega.Expect(corrupt).To(gomega.BeEmpty())
	gomega.Expect(records).To(gomega.HaveLen(1))
	return records[0]
}

// tickAfter moves the clock and runs one tick.
func (w *wakeWorld) tickAfter(step time.Duration) {
	w.now = w.now.Add(step)
	w.job.Tick(context.Background())
}

func (w *wakeWorld) holdLines() []string {
	var held []string
	for _, line := range w.lines {
		if strings.Contains(line, "result=hold") {
			held = append(held, line)
		}
	}
	return held
}

// expectHeld asserts the park is untouched, with exactly one hold line.
func (w *wakeWorld) expectHeld(before parkevent.Watch, pageBefore wakePage, reason string) {
	gomega.Expect(w.resumed).To(gomega.BeEmpty())
	gomega.Expect(*w.watch()).To(gomega.Equal(before))
	gomega.Expect(*w.pages[wakeTask]).To(gomega.Equal(pageBefore))
	gomega.Expect(w.cleared).To(gomega.BeEmpty())
	gomega.Expect(w.holdLines()).To(gomega.HaveLen(1))
	gomega.Expect(w.holdLines()[0]).To(gomega.ContainSubstring(reason))
}

func prAnswer(state, mergeable, reviews string) func([]string) ([]byte, error) {
	return func([]string) ([]byte, error) {
		return fmt.Appendf(nil, `{"headRefOid":"head1","mergeable":%q,"state":%q,"reviews":[%s]}`,
			mergeable, state, reviews), nil
	}
}

func reviewJSON(state, submittedAt, commit string) string {
	return fmt.Sprintf(`{"state":%q,"submittedAt":%q,"commit":{"oid":%q}}`, state, submittedAt, commit)
}

func tagsAnswer(nodes string) func([]string) ([]byte, error) {
	return func([]string) ([]byte, error) {
		return []byte(`{"data":{"repository":{"refs":{"nodes":[` + nodes + `]}}}}`), nil
	}
}

var openPR = prAnswer("OPEN", "MERGEABLE", "")

var _ = ginkgo.Describe("EventWakeJob", func() {
	var w *wakeWorld

	ginkgo.BeforeEach(func() { w = newWakeWorld() })

	// expectWakes asserts the next probe cycle resumes the task while the
	// registered re-check is still hours away.
	expectWakes := func() {
		recheck := w.watch().RecheckAt
		w.tickAfter(eventWakeProbeInterval)
		gomega.Expect(parkevent.IsFuture(recheck, w.now)).To(gomega.BeTrue())
		gomega.Expect(w.resumed).To(gomega.Equal([]string{wakeTask}), strings.Join(w.lines, "\n"))
		gomega.Expect(strings.Join(w.lines, "\n")).To(gomega.ContainSubstring("result=fired"))
		gomega.Expect(strings.Join(w.lines, "\n")).To(gomega.ContainSubstring(
			"job=event-wake action=due-park-watch result=resumed id=" + wakeTask))
	}

	ginkgo.Context("SC1 pull request events", func() {
		ginkgo.DescribeTable("wakes the task when the pull request reaches the state",
			func(state string, happened func([]string) ([]byte, error)) {
				w.github = openPR
				w.park(wakeTask, "the pr", "--wake-on", "pr:bborbe/repo#7:"+state)
				w.tickAfter(0)
				gomega.Expect(w.resumed).To(gomega.BeEmpty())
				w.github = happened
				expectWakes()
				gomega.Expect(w.ghCalls[0]).To(gomega.Equal([]string{
					"pr", "view", "7", "--repo", "bborbe/repo", "--json", eventWakePRFields,
				}))
			},
			ginkgo.Entry("merged", "merged", prAnswer("MERGED", "UNKNOWN", "")),
			ginkgo.Entry("closed", "closed", prAnswer("CLOSED", "UNKNOWN", "")),
			ginkgo.Entry("closed by merging", "closed", prAnswer("MERGED", "UNKNOWN", "")),
			ginkgo.Entry("conflicting", "conflicting", prAnswer("OPEN", "CONFLICTING", "")),
			ginkgo.Entry("reviewed", "reviewed", prAnswer("OPEN", "MERGEABLE",
				reviewJSON("CHANGES_REQUESTED", "2026-12-23T08:01:00Z", "head1"))),
			ginkgo.Entry("merged without a new review", "reviewed", prAnswer("MERGED", "UNKNOWN", "")),
			ginkgo.Entry("closed without a review", "reviewed", prAnswer("CLOSED", "UNKNOWN", "")),
			ginkgo.Entry("closed instead of merged", "merged", prAnswer("CLOSED", "UNKNOWN", "")),
			ginkgo.Entry("merged instead of conflicting", "conflicting", prAnswer("MERGED", "UNKNOWN", "")),
		)

		ginkgo.DescribeTable("does not take another state for the awaited one",
			func(state string, answer func([]string) ([]byte, error)) {
				w.github = answer
				w.park(wakeTask, "the pr", "--wake-on", "pr:bborbe/repo#7:"+state)
				w.tickAfter(eventWakeProbeInterval)
				gomega.Expect(w.ghCalls).To(gomega.HaveLen(1))
				gomega.Expect(w.resumed).To(gomega.BeEmpty())
				gomega.Expect(w.watch().FiredAt).To(gomega.BeEmpty())
			},
			ginkgo.Entry("still open", "merged", prAnswer("OPEN", "MERGEABLE", "")),
			ginkgo.Entry("mergeability still computed", "conflicting", prAnswer("OPEN", "UNKNOWN", "")),
			ginkgo.Entry("an approval from before the park", "reviewed", prAnswer("OPEN", "MERGEABLE",
				reviewJSON("APPROVED", "2026-12-23T07:59:00Z", "head1"))),
			ginkgo.Entry("a review of an older head", "reviewed", prAnswer("OPEN", "MERGEABLE",
				reviewJSON("APPROVED", "2026-12-23T08:01:00Z", "head0"))),
			ginkgo.Entry("a dismissed review", "reviewed", prAnswer("OPEN", "MERGEABLE",
				reviewJSON("DISMISSED", "2026-12-23T08:01:00Z", "head1"))),
		)

		ginkgo.It("retries a refused open well inside five minutes", func() {
			w.github = prAnswer("MERGED", "UNKNOWN", "")
			w.park(wakeTask, "the pr", "--wake-on", "pr:bborbe/repo#7:merged")
			w.resumeErr = &OpenRefusedError{Reason: "parked"}
			w.tickAfter(0)
			gomega.Expect(w.resumed).To(gomega.BeEmpty())
			w.resumeErr = nil
			w.tickAfter(EventWakeInterval)
			gomega.Expect(w.resumed).To(gomega.Equal([]string{wakeTask}))
		})
	})

	ginkgo.Context("SC2 release events", func() {
		const older = `{"name":"v0.9.0","compare":{"status":"AHEAD"}}`

		ginkgo.DescribeTable("wakes the task when a published tag contains the commit",
			func(spec string, nodes string) {
				w.github = tagsAnswer(older)
				w.park(wakeTask, "the release", "--wake-on", "release:bborbe/repo@"+wakeSHA+spec)
				w.tickAfter(0)
				gomega.Expect(w.resumed).To(gomega.BeEmpty())
				w.github = tagsAnswer(nodes)
				expectWakes()
			},
			ginkgo.Entry("the tag is ahead of the commit", "",
				`{"name":"v1.0.0","compare":{"status":"BEHIND"}},`+older),
			ginkgo.Entry("the tag is the commit", "", `{"name":"v1.0.0","compare":{"status":"IDENTICAL"}}`),
			ginkgo.Entry("a tag with the prefix", ":lib/", `{"name":"lib/v1.0.0","compare":{"status":"BEHIND"}}`),
		)

		ginkgo.DescribeTable("keeps waiting while no matching tag contains it",
			func(spec string, nodes string) {
				w.github = tagsAnswer(nodes)
				w.park(wakeTask, "the release", "--wake-on", "release:bborbe/repo@"+wakeSHA+spec)
				w.tickAfter(eventWakeProbeInterval)
				gomega.Expect(w.ghCalls).To(gomega.HaveLen(1))
				gomega.Expect(w.watch().FiredAt).To(gomega.BeEmpty())
			},
			ginkgo.Entry("no tag at all", "", ""),
			ginkgo.Entry("a diverged tag", "", `{"name":"v1.0.0","compare":{"status":"DIVERGED"}}`),
			ginkgo.Entry("the prefix only inside the name", ":lib/",
				`{"name":"other/lib/v1.0.0","compare":{"status":"BEHIND"}}`),
		)

		ginkgo.It("asks one bounded question however many tags the repo has", func() {
			w.github = tagsAnswer("")
			w.park(wakeTask, "the release", "--wake-on", "release:bborbe/repo@"+wakeSHA+":lib/")
			w.tickAfter(0)
			gomega.Expect(w.ghCalls).To(gomega.Equal([][]string{{
				"api", "graphql", "-f", "query=" + eventWakeReleaseQuery,
				"-f", "owner=bborbe", "-f", "name=repo", "-f", "sha=" + wakeSHA, "-f", "prefix=lib/",
			}}))
			gomega.Expect(eventWakeReleaseQuery).To(gomega.ContainSubstring("first:20"))
		})
	})

	ginkgo.Context("SC3 blocking task", func() {
		ginkgo.BeforeEach(func() {
			w.pages["Blocker"] = &wakePage{status: "in_progress"}
			w.park(wakeTask, "the blocker", "--wake-on", "task:Blocker")
			w.tickAfter(0)
			gomega.Expect(w.resumed).To(gomega.BeEmpty())
		})

		ginkgo.It("wakes the task when the blocker is completed", func() {
			w.pages["Blocker"].status = "completed"
			expectWakes()
			gomega.Expect(w.ghCalls).To(gomega.BeEmpty())
		})

		ginkgo.It("keeps waiting when the blocker is aborted", func() {
			w.pages["Blocker"].status = "aborted"
			w.tickAfter(eventWakeProbeInterval)
			gomega.Expect(w.watch().FiredAt).To(gomega.BeEmpty())
		})
	})

	ginkgo.DescribeTable("SC4 leaves a park without a structured event to the clock",
		func(event string) {
			w.github = prAnswer("MERGED", "UNKNOWN", "")
			w.park(wakeTask, event)
			before, page := *w.watch(), *w.pages[wakeTask]
			for range 10 {
				w.tickAfter(eventWakeProbeInterval)
			}
			// Past its re-check it belongs to the keep-alive's due scan, not to this job.
			w.tickAfter(9 * time.Hour)
			gomega.Expect(w.ghCalls).To(gomega.BeEmpty())
			gomega.Expect(w.resumed).To(gomega.BeEmpty())
			gomega.Expect(*w.watch()).To(gomega.Equal(before))
			gomega.Expect(*w.pages[wakeTask]).To(gomega.Equal(page))
			gomega.Expect(w.lines).To(gomega.BeEmpty())
		},
		ginkgo.Entry("date-only", "until 2026-12-24"),
		ginkgo.Entry("free text naming a merged pull request", "bborbe/repo#7 merged"),
		ginkgo.Entry("a measurement window after a merge", "bborbe/repo#7 merged, then a 24 h window"),
	)

	ginkgo.Context("SC5 a probe that cannot be read", func() {
		ginkgo.DescribeTable("holds the park and logs one line",
			func(spec string, answer func([]string) ([]byte, error), reason string) {
				w.github = answer
				w.park(wakeTask, "the event", "--wake-on", spec)
				before, page := *w.watch(), *w.pages[wakeTask]
				w.tickAfter(eventWakeProbeInterval)
				w.expectHeld(before, page, reason)
			},
			ginkgo.Entry("gh fails (rate limit, no token)", "pr:bborbe/repo#7:merged",
				func([]string) ([]byte, error) { return nil, stderrors.New("API rate limit exceeded") }, "rate limit"),
			ginkgo.Entry("the read times out", "pr:bborbe/repo#7:merged",
				func([]string) ([]byte, error) { return nil, context.DeadlineExceeded }, "deadline exceeded"),
			ginkgo.Entry("the answer is not JSON", "pr:bborbe/repo#7:merged",
				func([]string) ([]byte, error) { return []byte("<html>"), nil }, "decode pull request"),
			ginkgo.Entry("the answer is empty JSON", "pr:bborbe/repo#7:closed",
				func([]string) ([]byte, error) { return []byte("{}"), nil }, "no head commit"),
			ginkgo.Entry("the state is unknown", "pr:bborbe/repo#7:closed", prAnswer("LOCKED", "", ""), "unknown pull request state"),
			ginkgo.Entry("the tag read fails", "release:bborbe/repo@"+wakeSHA,
				func([]string) ([]byte, error) { return nil, stderrors.New("exit status 1") }, "read tags"),
			ginkgo.Entry("the tag answer carries errors", "release:bborbe/repo@"+wakeSHA,
				func([]string) ([]byte, error) {
					return []byte(`{"errors":[{}],"data":{"repository":{"refs":{"nodes":[{"name":"v1","compare":{"status":"BEHIND"}}]}}}}`), nil
				}, "incomplete"),
		)

		ginkgo.It("holds when the blocking task cannot be read", func() {
			w.pages["Blocker"] = &wakePage{status: "in_progress"}
			w.park(wakeTask, "the blocker", "--wake-on", "task:Blocker")
			before, page := *w.watch(), *w.pages[wakeTask]
			delete(w.pages, "Blocker")
			w.tickAfter(eventWakeProbeInterval)
			w.expectHeld(before, page, "read blocking task failed")
		})

		ginkgo.It("holds on a watch whose event was tampered with, without running a command", func() {
			w.github = prAnswer("MERGED", "", "")
			w.park(wakeTask, "the event", "--wake-on", "pr:bborbe/repo#7:merged")
			record := w.watch()
			record.WakeOn.Repo = "--web/x"
			_, err := w.deps.Store.Write(context.Background(), record.Slug, record)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			w.tickAfter(eventWakeProbeInterval)
			w.expectHeld(*record, *w.pages[wakeTask], "invalid pull request")
			gomega.Expect(w.ghCalls).To(gomega.BeEmpty())
		})

		ginkgo.It("reports an unreadable watch file once and wakes nothing", func() {
			gomega.Expect(os.MkdirAll(w.deps.Store.Dir, 0o750)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(
				filepath.Join(w.deps.Store.Dir, "broken.json"), []byte("{"), 0o600)).To(gomega.Succeed())
			w.tickAfter(eventWakeProbeInterval)
			w.tickAfter(eventWakeProbeInterval)
			gomega.Expect(w.holdLines()).To(gomega.HaveLen(1))
			gomega.Expect(w.holdLines()[0]).To(gomega.ContainSubstring("broken.json"))
			gomega.Expect(w.resumed).To(gomega.BeEmpty())
		})
	})

	ginkgo.Context("SC6 negative guarantees", func() {
		ginkgo.BeforeEach(func() {
			w.github = prAnswer("MERGED", "UNKNOWN", "")
			w.park(wakeTask, "the pr", "--wake-on", "pr:bborbe/repo#7:merged")
		})

		ginkgo.DescribeTable("never overrides a page or an operator",
			func(change func(), reason string) {
				change()
				before, page := *w.watch(), *w.pages[wakeTask]
				w.tickAfter(eventWakeProbeInterval)
				w.expectHeld(before, page, reason)
			},
			ginkgo.Entry("status hold", func() { w.pages[wakeTask].status = "hold" }, "status hold"),
			ginkgo.Entry("a completed task", func() { w.pages[wakeTask].status = "completed" }, "status completed"),
			ginkgo.Entry("an aborted task", func() { w.pages[wakeTask].status = "aborted" }, "status aborted"),
			ginkgo.Entry("an operator-held session", func() { w.holdState = HoldHeld }, "held by the operator"),
			ginkgo.Entry("an unreadable hold", func() { w.holdState = HoldUnknown }, "hold unknown"),
			ginkgo.Entry("no hold check wired", func() { w.job.Hold = nil }, "not configured"),
			ginkgo.Entry("a defer_date moved on purpose",
				func() { w.pages[wakeTask].deferDate = "2026-12-24T08:00:00Z" }, "is not the watch's re-check"),
			ginkgo.Entry("a date-only defer_date",
				func() { w.pages[wakeTask].deferDate = "2026-12-23" }, "date-only"),
			ginkgo.Entry("no defer_date", func() { w.pages[wakeTask].deferDate = "" }, "no comparable defer_date"),
		)

		ginkgo.It("compares the defer_date as an instant, not as text", func() {
			w.pages[wakeTask].deferDate = "2026-12-23T17:00:00+01:00"
			expectWakes()
		})

		ginkgo.It("keeps a defer_date that is moved while the holds are read", func() {
			before := *w.watch()
			moved := "2026-12-24T08:00:00Z"
			w.job.Hold = func(context.Context, string) (HoldState, error) {
				w.pages[wakeTask].deferDate = moved
				return HoldNotHeld, nil
			}
			w.tickAfter(eventWakeProbeInterval)
			w.expectHeld(before, wakePage{status: "in_progress", deferDate: moved, session: wakeSession},
				"is not the watch's re-check")
		})

		ginkgo.It("does not cut a measurement window that replaced the pull request wait", func() {
			w.park(wakeTask, "bborbe/repo#7 merged, 24 h window")
			w.tickAfter(eventWakeProbeInterval)
			gomega.Expect(w.watch().WakeOn).To(gomega.BeNil())
			gomega.Expect(w.ghCalls).To(gomega.BeEmpty())
			gomega.Expect(w.resumed).To(gomega.BeEmpty())
		})

		ginkgo.It("wakes once for one occurrence, also after the session parks on it again", func() {
			expectWakes()
			for range 10 {
				w.tickAfter(eventWakeProbeInterval)
			}
			gomega.Expect(w.resumed).To(gomega.HaveLen(1))

			w.park(wakeTask, "the pr", "--repark", "--wake-on", "pr:bborbe/repo#7:merged")
			for range 10 {
				w.tickAfter(eventWakeProbeInterval)
			}
			gomega.Expect(w.resumed).To(gomega.HaveLen(1))
			gomega.Expect(w.watch().FiredEvent).To(gomega.Equal("merged"))
		})

		ginkgo.It("does not wake for a second review until the session parks on one again", func() {
			w.park(wakeTask, "the review", "--wake-on", "pr:bborbe/repo#7:reviewed")
			w.github = prAnswer("OPEN", "MERGEABLE", reviewJSON("COMMENTED", "2026-12-23T08:01:00Z", "head1"))
			expectWakes()
			w.github = prAnswer("OPEN", "MERGEABLE", reviewJSON("APPROVED", "2026-12-23T08:03:00Z", "head1"))
			for range 3 {
				w.tickAfter(eventWakeProbeInterval)
			}
			gomega.Expect(w.resumed).To(gomega.HaveLen(1))

			w.park(wakeTask, "the review", "--repark", "--wake-on", "pr:bborbe/repo#7:reviewed")
			w.tickAfter(eventWakeProbeInterval)
			gomega.Expect(w.resumed).To(gomega.HaveLen(1), "the approval is older than the new park")
			w.github = prAnswer("OPEN", "MERGEABLE",
				reviewJSON("APPROVED", parkevent.Iso(w.now), "head1"))
			w.tickAfter(eventWakeProbeInterval)
			gomega.Expect(w.resumed).To(gomega.HaveLen(2))
		})

		ginkgo.It("lifts the resume-churn hold when the event happens, not before", func() {
			ctx := context.Background()
			dir := ginkgo.GinkgoT().TempDir()
			row := FlaggedRow{Kind: "task", Vault: wakeVault, Name: wakeTask, SessionID: wakeSession}
			seedResumeChurn(dir, row.Key(), progressReading(row), resumeChurnLimit, w.now)
			tick := &FlaggedTick{CacheDir: dir}
			w.job.ClearChurn = tick.ClearResumeChurn
			churned := func() bool {
				_, held := tick.resumeChurnFor(ctx).Withheld(row.Key(), progressReading(row))
				return held
			}

			w.github = openPR
			w.tickAfter(0)
			gomega.Expect(churned()).To(gomega.BeTrue())

			w.github = prAnswer("MERGED", "UNKNOWN", "")
			expectWakes()
			gomega.Expect(churned()).To(gomega.BeFalse())
			// A restarted daemon reads the count from disk.
			_, held := newResumeChurnTracker(dir).Withheld(row.Key(), progressReading(row))
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("waits for the keep-alive's due scan instead of resuming beside it", func() {
			guard := &sync.Mutex{}
			w.job.Due.Guard = guard
			guard.Lock()
			done := make(chan struct{})
			go func() {
				defer ginkgo.GinkgoRecover()
				defer close(done)
				w.tickAfter(0)
			}()
			gomega.Consistently(done, 100*time.Millisecond).ShouldNot(gomega.BeClosed())
			guard.Unlock()
			gomega.Eventually(done, 5*time.Second).Should(gomega.BeClosed())
			gomega.Expect(w.resumed).To(gomega.Equal([]string{wakeTask}))
		})

		ginkgo.It("does not resume a task whose session is still live", func() {
			w.live = ParkLiveYes
			w.tickAfter(eventWakeProbeInterval)
			gomega.Expect(w.watch().FiredAt).NotTo(gomega.BeEmpty())
			gomega.Expect(w.resumed).To(gomega.BeEmpty())
		})

		ginkgo.It("does not resume after a hold that arrived between the fire and the open", func() {
			w.resumeErr = &OpenRefusedError{Reason: "parked"}
			w.tickAfter(0)
			w.resumeErr, w.holdState = nil, HoldHeld
			w.tickAfter(EventWakeInterval)
			gomega.Expect(w.resumed).To(gomega.BeEmpty())
		})

		ginkgo.It("holds on a watch another process is writing, without waiting for it", func() {
			before, page := *w.watch(), *w.pages[wakeTask]
			release, locked := make(chan struct{}), make(chan struct{})
			released := make(chan error, 1)
			go func() {
				released <- w.deps.Store.WithLock(context.Background(), before.Slug, func() error {
					close(locked)
					<-release
					return nil
				})
			}()
			<-locked
			ticked := make(chan struct{})
			go func() {
				defer ginkgo.GinkgoRecover()
				defer close(ticked)
				w.tickAfter(0)
			}()
			select {
			case <-ticked:
			case <-time.After(5 * time.Second):
				close(release)
				ginkgo.Fail("the tick waited for the lock")
			}
			w.expectHeld(before, page, "lock ")
			close(release)
			gomega.Expect(<-released).To(gomega.Succeed())
			expectWakes()
		})

		ginkgo.Context("with a second task on the watch", func() {
			ginkgo.BeforeEach(func() {
				w.pages["Peer"] = &wakePage{status: "in_progress", session: "session-2"}
			})

			ginkgo.DescribeTable("passes over a finished member, also a held one",
				func(status string) {
					w.park("Peer", "the pr")
					w.pages["Peer"].status = status
					peerDate := w.pages["Peer"].deferDate
					w.job.Hold = func(_ context.Context, session string) (HoldState, error) {
						if session == "session-2" {
							return HoldHeld, nil
						}
						return HoldNotHeld, nil
					}
					w.job.Due.Repark = nil
					expectWakes()
					gomega.Expect(w.pages["Peer"].deferDate).To(gomega.Equal(peerDate))
				},
				ginkgo.Entry("completed", "completed"),
				ginkgo.Entry("aborted", "aborted"),
			)

			ginkgo.It("still holds everyone for a member on hold", func() {
				w.park("Peer", "the pr")
				w.pages["Peer"].status = "hold"
				before, page := *w.watch(), *w.pages[wakeTask]
				w.tickAfter(0)
				w.expectHeld(before, page, "'Peer' is status hold")
			})

			ginkgo.It("wakes both when the second one joined with an earlier re-check", func() {
				w.park("Peer", "the pr", "--recheck", parkevent.Iso(w.now.Add(4*time.Hour)))
				w.tickAfter(0)
				gomega.Expect(w.resumed).To(gomega.ConsistOf(wakeTask, "Peer"), strings.Join(w.lines, "\n"))
			})
		})

		ginkgo.It("drops the shared row cache only when a task is about to be opened", func() {
			refreshed := 0
			w.job.RefreshRows = func() { refreshed++ }
			w.live = ParkLiveYes
			w.tickAfter(0)
			gomega.Expect(w.watch().FiredAt).NotTo(gomega.BeEmpty())
			w.tickAfter(EventWakeInterval)
			gomega.Expect(refreshed).To(gomega.Equal(0))
			w.live = ParkLiveNo
			w.tickAfter(eventWakeMaxRetryDelay)
			gomega.Expect(w.resumed).To(gomega.HaveLen(1))
			gomega.Expect(refreshed).To(gomega.Equal(1))
		})

		ginkgo.It("releases the row cache at the end of every tick", func() {
			released := 0
			w.job.ReleaseRows = func() { released++ }
			w.tickAfter(0)
			w.tickAfter(EventWakeInterval)
			gomega.Expect(released).To(gomega.Equal(2))
		})

		ginkgo.It("puts the first page back when a second one cannot be written", func() {
			w.pages["Zweite"] = &wakePage{status: "in_progress", session: "session-2"}
			w.park("Zweite", "the pr", "--subject", "task:Zweite")
			before, page := *w.watch(), *w.pages[wakeTask]
			w.setError["Zweite"] = stderrors.New("disk full")
			w.tickAfter(eventWakeProbeInterval)
			w.expectHeld(before, page, "disk full")
		})
	})

	ginkgo.Context("SC8 GitHub use", func() {
		parkMany := func(count int, spec func(i int) string) {
			for i := range count {
				task := fmt.Sprintf("Task %02d", i)
				w.pages[task] = &wakePage{status: "in_progress", session: fmt.Sprintf("session-%02d", i)}
				w.park(task, fmt.Sprintf("event %02d", i), "--wake-on", spec(i))
			}
		}

		ginkgo.It("reads one pull request once for all its watches and states the count", func() {
			w.github = openPR
			parkMany(5, func(i int) string {
				return "pr:bborbe/repo#7:" + []string{"merged", "closed", "reviewed", "conflicting", "merged"}[i]
			})
			w.tickAfter(0)
			gomega.Expect(w.ghCalls).To(gomega.HaveLen(1))
			gomega.Expect(w.lines).To(gomega.Equal([]string{
				"job=event-wake action=cycle armed=5 probed=5 github_calls=1 fired=0 held=0",
			}))
		})

		ginkgo.It("caps the reads of a cycle and starts the next one with the rest", func() {
			w.github = openPR
			parkMany(eventWakeMaxGitHubReads+5, func(i int) string {
				return fmt.Sprintf("pr:bborbe/repo#%d:merged", i+1)
			})
			w.tickAfter(0)
			gomega.Expect(w.ghCalls).To(gomega.HaveLen(eventWakeMaxGitHubReads))
			w.tickAfter(eventWakeProbeInterval)
			gomega.Expect(w.ghCalls).To(gomega.HaveLen(2 * eventWakeMaxGitHubReads))
			numbers := map[string]struct{}{}
			for _, call := range w.ghCalls {
				numbers[call[2]] = struct{}{}
			}
			gomega.Expect(numbers).To(gomega.HaveLen(eventWakeMaxGitHubReads + 5))
		})

		ginkgo.It("does not probe between two cycles", func() {
			w.github = openPR
			w.park(wakeTask, "the pr", "--wake-on", "pr:bborbe/repo#7:merged")
			for range 8 {
				w.tickAfter(EventWakeInterval)
			}
			gomega.Expect(w.ghCalls).To(gomega.HaveLen(1))
			w.tickAfter(EventWakeInterval)
			gomega.Expect(w.ghCalls).To(gomega.HaveLen(2))
		})

		ginkgo.It("opens at most three tasks per run", func() {
			w.github = prAnswer("MERGED", "UNKNOWN", "")
			parkMany(5, func(int) string { return "pr:bborbe/repo#7:merged" })
			w.tickAfter(0)
			gomega.Expect(w.resumed).To(gomega.HaveLen(eventWakeMaxResumes))
			w.tickAfter(EventWakeInterval)
			gomega.Expect(w.resumed).To(gomega.HaveLen(5))
		})
	})
})

var _ = ginkgo.Describe("VaultReadCache Clear", func() {
	ginkgo.It("drops the rows and does not store a fetch that started before it", func() {
		ctx := context.Background()
		now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
		cache := NewVaultReadCache(time.Minute, 4, func() time.Time { return now })
		fetches := 0
		read := func(during func()) {
			_, err := cache.Rows(ctx, "key", func(context.Context) ([]VaultAPIRow, error) {
				fetches++
				during()
				return []VaultAPIRow{{Title: "row"}}, nil
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}
		read(func() {})
		read(func() {})
		gomega.Expect(fetches).To(gomega.Equal(1))

		cache.Clear()
		read(func() { now = now.Add(time.Second); cache.Clear() })
		gomega.Expect(fetches).To(gomega.Equal(2))
		read(func() {})
		gomega.Expect(fetches).To(gomega.Equal(3))
	})
})
