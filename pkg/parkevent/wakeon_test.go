// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ParseWakeOn", func() {
	ginkgo.DescribeTable("accepts and renders each form",
		func(raw string, want WakeOn) {
			wake, err := ParseWakeOn(context.Background(), raw)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(*wake).To(gomega.Equal(want))
			gomega.Expect(wake.Spec()).To(gomega.Equal(raw))
		},
		ginkgo.Entry("pull request", "pr:bborbe/repo.x#12:merged",
			WakeOn{Kind: "pr", Repo: "bborbe/repo.x", Number: 12, State: "merged"}),
		ginkgo.Entry("release", "release:bborbe/repo@bb8c1498",
			WakeOn{Kind: "release", Repo: "bborbe/repo", SHA: "bb8c1498"}),
		ginkgo.Entry("release with a tag prefix", "release:bborbe/repo@bb8c1498:lib/v",
			WakeOn{Kind: "release", Repo: "bborbe/repo", SHA: "bb8c1498", TagPrefix: "lib/v"}),
		ginkgo.Entry("task", "task:private-personal/Ship It: Part 2",
			WakeOn{Kind: "task", Vault: "private-personal", Task: "Ship It: Part 2"}),
	)

	ginkgo.DescribeTable("refuses what is incomplete or unsafe as an argument",
		func(raw string) {
			_, err := ParseWakeOn(context.Background(), raw)
			gomega.Expect(err).To(gomega.HaveOccurred())
		},
		ginkgo.Entry("no kind", "bborbe/repo#1"),
		ginkgo.Entry("unknown kind", "host:sun"),
		ginkgo.Entry("no state", "pr:bborbe/repo#1"),
		ginkgo.Entry("unknown state", "pr:bborbe/repo#1:approved"),
		ginkgo.Entry("no repo", "pr:#1:merged"),
		ginkgo.Entry("number zero", "pr:bborbe/repo#0:merged"),
		ginkgo.Entry("flag as owner", "pr:--web/repo#1:merged"),
		ginkgo.Entry("three path parts", "pr:a/b/c#1:merged"),
		ginkgo.Entry("newline in the repo", "pr:bborbe/repo\n#1:merged"),
		ginkgo.Entry("no sha", "release:bborbe/repo"),
		ginkgo.Entry("a branch instead of a sha", "release:bborbe/repo@master"),
		ginkgo.Entry("shell in the sha", "release:bborbe/repo@bb8c1498;id"),
		ginkgo.Entry("flag as tag prefix", "release:bborbe/repo@bb8c1498:-x"),
		ginkgo.Entry("empty title", "task:"),
		ginkgo.Entry("flag as title", "task:--help"),
		ginkgo.Entry("path as title", "task:vault/../x"),
	)
})

var _ = ginkgo.Describe("SC7 register --wake-on", func() {
	const recheck = "2026-12-24T08:00:00+01:00"
	var dir string
	var now time.Time
	var deps *Deps
	var fields map[string]string
	var status map[string]string
	var omitVault bool

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		now = time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
		fields, status, omitVault = map[string]string{}, map[string]string{}, false
		page := filepath.Join(dir, "page.md")
		gomega.Expect(os.WriteFile(page, []byte("# Progress\n"), 0o600)).To(gomega.Succeed())
		deps = &Deps{
			Now:      func() time.Time { return now },
			Store:    &Store{Dir: filepath.Join(dir, "store")},
			Liveness: func(context.Context, string) string { return "no" },
			VaultCLI: func(_ context.Context, args ...string) (string, string, int, error) {
				if args[1] == "set" {
					fields[args[2]+"/"+args[3]] = args[4]
					return "", "", 0, nil
				}
				if args[2] == "Missing" {
					return "", "not found", 1, nil
				}
				state := "next"
				if set, ok := status[args[2]]; ok {
					state = set
				}
				vaultField := `"vault":"private-personal",`
				if omitVault {
					vaultField = ""
				}
				return `{"name":"` + args[2] + `",` + vaultField + `"status":"` + state +
					`","defer_date":"` + fields[args[2]+"/defer_date"] + `","file_path":"` + page + `"}`, "", 0, nil
			},
		}
	})

	run := func(args ...string) (int, string) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), deps, args, &stdout, &stderr)
		return code, stdout.String() + stderr.String()
	}
	register := func(task, session, event string, extra ...string) (int, string) {
		return run(append([]string{
			"register", "--task", task, "--session", session, "--event", event, "--recheck", recheck,
		}, extra...)...)
	}
	only := func() *Watch {
		records, corrupt := deps.Store.All()
		gomega.Expect(corrupt).To(gomega.BeEmpty())
		gomega.Expect(records).To(gomega.HaveLen(1))
		return records[0]
	}

	ginkgo.It("writes the event to the watch, the page and the list", func() {
		code, out := register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(out).To(gomega.ContainSubstring("wake-on: pr:bborbe/repo#7:merged"))
		gomega.Expect(*only().WakeOn).To(gomega.Equal(WakeOn{
			Kind: "pr", Repo: "bborbe/repo", Number: 7, State: "merged", Since: "2026-12-23T08:00:00+00:00",
		}))
		field := fields["Task/park_event"]
		gomega.Expect(field).To(gomega.Equal("the merge [wake-on pr:bborbe/repo#7:merged]"))
		gomega.Expect(deps.Store.Find(field).Slug).To(gomega.Equal(only().Slug))

		_, list := run("list", "--json")
		gomega.Expect(list).To(gomega.ContainSubstring(`"wake_on": {`))

		code, out = run("release", "--event", field, "--session", "s1")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
	})

	ginkgo.It("loads, lists and rewrites a record from before the field unchanged", func() {
		old := `{
  "event": "bborbe/repo#7 merged",
  "slug": "old-watch",
  "recheck_at": "2026-12-24T08:00:00+01:00",
  "created_at": "2026-12-22T08:00:00+01:00",
  "sessions": [
    "s1"
  ],
  "tasks": {
    "s1": "Task"
  },
  "repark_count": 3
}
`
		path := filepath.Join(deps.Store.Dir, "old-watch.json")
		gomega.Expect(os.MkdirAll(deps.Store.Dir, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, []byte(old), 0o600)).To(gomega.Succeed())

		_, err := deps.Store.Write(context.Background(), "old-watch", only())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		rewritten, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(rewritten)).To(gomega.Equal(old))

		_, list := run("list", "--json")
		gomega.Expect(list).NotTo(gomega.ContainSubstring("wake_on"))
		gomega.Expect(list).NotTo(gomega.ContainSubstring("fired"))
	})

	ginkgo.DescribeTable("hints at --wake-on without inferring it",
		func(event string, hinted bool) {
			code, out := register("Task", "s1", event)
			gomega.Expect(code).To(gomega.Equal(ExitOK), out)
			gomega.Expect(only().WakeOn).To(gomega.BeNil())
			gomega.Expect(fields["Task/park_event"]).To(gomega.Equal(event))
			if hinted {
				gomega.Expect(out).To(gomega.ContainSubstring("hint: "))
			} else {
				gomega.Expect(out).NotTo(gomega.ContainSubstring("hint: "))
			}
		},
		ginkgo.Entry("a qualified pull request", "bborbe/repo#7 merged, then a 24 h window", true),
		ginkgo.Entry("a pull request URL", "https://github.com/bborbe/repo/pull/7 review", true),
		ginkgo.Entry("a bare number", "review on PR #7", true),
		ginkgo.Entry("a clock", "nightly run 2026-12-24", false),
	)

	ginkgo.It("prints no hint when the event is structured", func() {
		_, out := register("Task", "s1", "bborbe/repo#7", "--wake-on", "pr:bborbe/repo#7:merged")
		gomega.Expect(out).NotTo(gomega.ContainSubstring("hint: "))
	})

	ginkgo.It("keeps the event on a re-park of the same text and drops it on a new one", func() {
		register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
		slug := only().Slug
		code, out := register("Task", "s1", slug, "--repark")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(only().WakeOn).NotTo(gomega.BeNil())

		code, out = register("Task", "s1", "a 24 h window")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(only().Slug).To(gomega.Equal(slug))
		gomega.Expect(only().WakeOn).To(gomega.BeNil())
		gomega.Expect(fields["Task/park_event"]).To(gomega.Equal("a 24 h window"))
	})

	ginkgo.It("moves the review baseline to the newest registration of the session", func() {
		register("Task", "s1", "the review", "--wake-on", "pr:bborbe/repo#7:reviewed")
		now = now.Add(time.Hour)
		register("Task", "s1", "the review", "--wake-on", "pr:bborbe/repo#7:reviewed")
		gomega.Expect(only().WakeOn.Since).To(gomega.Equal("2026-12-23T09:00:00+00:00"))
	})

	ginkgo.It("keeps the baseline of a peer that is already waiting", func() {
		register("Task", "s1", "the review", "--wake-on", "pr:bborbe/repo#7:reviewed")
		now = now.Add(time.Hour)
		code, out := register("Peer", "s2", "the review", "--wake-on", "pr:bborbe/repo#7:reviewed")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(only().Sessions).To(gomega.HaveLen(2))
		gomega.Expect(only().WakeOn.Since).To(gomega.Equal("2026-12-23T08:00:00+00:00"))
	})

	ginkgo.It("refuses to give a peer's clock park an early wake", func() {
		register("Peer", "s2", "the merge")
		code, out := register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
		gomega.Expect(code).To(gomega.Equal(ExitUsage))
		gomega.Expect(out).To(gomega.ContainSubstring("shared with other tasks"))
		gomega.Expect(only().WakeOn).To(gomega.BeNil())
		gomega.Expect(only().Sessions).To(gomega.Equal([]string{"s2"}))
	})

	ginkgo.DescribeTable("refuses a re-park that takes away the event a peer waits for",
		func(event string, extra ...string) {
			register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
			register("Peer", "s2", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
			before := *only()
			code, out := register("Task", "s1", event, append([]string{"--repark"}, extra...)...)
			gomega.Expect(code).To(gomega.Equal(ExitUsage), out)
			gomega.Expect(out).To(gomega.ContainSubstring("shared with other tasks"))
			gomega.Expect(*only()).To(gomega.Equal(before))

			// The way out the refusal names.
			code, out = run("release", "--event", before.Slug, "--session", "s1")
			gomega.Expect(code).To(gomega.Equal(ExitOK), out)
			code, out = register("Task", "s1", "something else", extra...)
			gomega.Expect(code).To(gomega.Equal(ExitOK), out)
			gomega.Expect(deps.Store.Find(before.Slug).WakeOn).To(gomega.Equal(before.WakeOn))
			gomega.Expect(deps.Store.Find("something else").Slug).NotTo(gomega.Equal(before.Slug))
		},
		ginkgo.Entry("another event", "the merge", "--wake-on", "pr:bborbe/repo#8:merged"),
		ginkgo.Entry("no event under a new text", "a 24 h window"),
	)

	ginkgo.It("lets a new session of the same task replace the event", func() {
		register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
		code, out := register("Task", "s9", "the next merge", "--repark", "--wake-on", "pr:bborbe/repo#8:merged")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(only().WakeOn.Number).To(gomega.Equal(8))
	})

	ginkgo.It("keeps the subject while a peer still parks the same task", func() {
		register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
		code, out := register("Task", "s2", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		slug := only().Slug

		code, out = run("release", "--event", slug, "--session", "s1")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(only().Subject).To(gomega.Equal("task:Task"))

		code, out = register("Task", "s2", "the next merge", "--repark", "--wake-on", "pr:bborbe/repo#8:merged")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(only().Slug).To(gomega.Equal(slug))
		gomega.Expect(only().WakeOn.Number).To(gomega.Equal(8))
	})

	ginkgo.Context("a peer that joins with an earlier re-check", func() {
		const earlier = "2026-12-23T18:00:00+01:00"

		ginkgo.It("moves the waiting pages with the watch", func() {
			register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
			_, out := register("Peer", "s2", "the merge", "--recheck", earlier)
			gomega.Expect(only().RecheckAt).To(gomega.Equal(earlier))
			gomega.Expect(fields["Task/defer_date"]).To(gomega.Equal(earlier))
			gomega.Expect(out).To(gomega.ContainSubstring("advanced: Task\n"))
		})

		ginkgo.DescribeTable("leaves a page alone and says so",
			func(change func(), reason string) {
				register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
				change()
				before := fields["Task/defer_date"]
				code, out := register("Peer", "s2", "the merge", "--recheck", earlier)
				gomega.Expect(code).To(gomega.Equal(ExitOK), out)
				gomega.Expect(fields["Task/defer_date"]).To(gomega.Equal(before))
				gomega.Expect(out).To(gomega.ContainSubstring("not advanced: Task ("))
				gomega.Expect(out).To(gomega.ContainSubstring(reason))
			},
			ginkgo.Entry("moved on purpose", func() { fields["Task/defer_date"] = "2026-12-30T08:00:00Z" }, "is not the watch's re-check"),
			ginkgo.Entry("finished", func() { status["Task"] = "completed" }, "status completed"),
		)

		ginkgo.It("changes nothing on a watch without a structured event", func() {
			register("Task", "s1", "the window")
			_, out := register("Peer", "s2", "the window", "--recheck", earlier)
			gomega.Expect(only().RecheckAt).To(gomega.Equal(earlier))
			gomega.Expect(fields["Task/defer_date"]).To(gomega.Equal(recheck))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("advanced"))
		})
	})

	ginkgo.It("says a fired event is not armed until --wake-on is passed again", func() {
		register("Task", "s1", "the merge", "--wake-on", "pr:bborbe/repo#7:merged")
		record := only()
		record.FiredAt, record.FiredEvent = "2026-12-23T08:00:00+00:00", "merged"
		_, err := deps.Store.Write(context.Background(), record.Slug, record)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		_, out := register("Task", "s1", "the merge", "--repark")
		gomega.Expect(out).To(gomega.ContainSubstring("wake-on: NOT ARMED"))
		gomega.Expect(out).To(gomega.ContainSubstring("register with --wake-on"))

		_, out = register("Task", "s1", "the merge", "--repark", "--wake-on", "pr:bborbe/repo#7:merged")
		gomega.Expect(out).NotTo(gomega.ContainSubstring("NOT ARMED"))
	})

	ginkgo.It("pins a blocking task to the vault it resolved in", func() {
		code, out := register("Task", "s1", "the blocker", "--wake-on", "task:Blocker")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(only().WakeOn.Spec()).To(gomega.Equal("task:private-personal/Blocker"))
	})

	ginkgo.It("keeps --vault when vault-cli answers without a vault", func() {
		omitVault = true
		code, out := run("register", "--task", "Task", "--session", "s1", "--event", "the blocker",
			"--recheck", recheck, "--vault", "private-personal", "--wake-on", "task:Blocker")
		gomega.Expect(code).To(gomega.Equal(ExitOK), out)
		gomega.Expect(only().WakeOn.Spec()).To(gomega.Equal("task:private-personal/Blocker"))
	})

	ginkgo.DescribeTable("refuses an event that could never wake the task and stores nothing",
		func(task string, wakeOn string, reason string) {
			code, out := register(task, "s1", "the event", "--wake-on", wakeOn)
			gomega.Expect(code).To(gomega.Equal(ExitUsage))
			gomega.Expect(out).To(gomega.ContainSubstring(reason))
			records, _ := deps.Store.All()
			gomega.Expect(records).To(gomega.BeEmpty())
		},
		ginkgo.Entry("no task to wake", "", "pr:bborbe/repo#7:merged", "needs --task"),
		ginkgo.Entry("a malformed event", "Task", "pr:bborbe/repo", "--wake-on"),
		ginkgo.Entry("a blocking task that does not exist", "Task", "task:Missing", "cannot be read"),
		ginkgo.Entry("the parked task itself", "Task", "task:Task", "the parked task itself"),
	)
})
