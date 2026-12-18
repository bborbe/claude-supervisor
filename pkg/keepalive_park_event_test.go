// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("park-event due", func() {
	ctx := context.Background()

	ginkgo.Describe("ParkEventDue.DueTasks", func() {
		ginkgo.It("returns the distinct task names across due watches", func() {
			parsed := ParkEventDue{Due: []ParkEventWatch{
				{Tasks: map[string]string{"s1": "task-a", "s2": "task-b"}},
				{Tasks: map[string]string{"s3": "task-a"}},
			}}

			gomega.Expect(parsed.DueTasks()).To(gomega.Equal([]string{"task-a", "task-b"}))
		})

		ginkgo.It("returns nothing when no watch is due", func() {
			gomega.Expect(ParkEventDue{Store: "readable"}.DueTasks()).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("ParkEventDue.DueTaskRows", func() {
		ginkgo.It("carries the liveness word per task", func() {
			parsed := ParkEventDue{Due: []ParkEventWatch{
				{
					Slug:  "watch-a",
					Tasks: map[string]string{"s1": "task-a", "s2": "task-b"},
					Live:  map[string]string{"s1": "yes", "s2": "no"},
				},
			}}

			gomega.Expect(parsed.DueTaskRows()).To(gomega.Equal([]DueParkTask{
				{Task: "task-a", Live: ParkLiveYes, Watches: []DueParkWatchRef{{Slug: "watch-a", Session: "s1"}}},
				{Task: "task-b", Live: ParkLiveNo, Watches: []DueParkWatchRef{{Slug: "watch-a", Session: "s2"}}},
			}))
		})

		// ⚠️ A task carried by several watches takes the STRONGEST word: one live
		// member withholds the resume even when another watch's member is dead.
		ginkgo.It("takes the strongest liveness across watches for one task", func() {
			parsed := ParkEventDue{Due: []ParkEventWatch{
				{Slug: "w1", Tasks: map[string]string{"s1": "task-a"}, Live: map[string]string{"s1": "no"}},
				{Slug: "w2", Tasks: map[string]string{"s2": "task-a"}, Live: map[string]string{"s2": "yes"}},
				{Slug: "w3", Tasks: map[string]string{"s3": "task-b"}, Live: map[string]string{"s3": "no"}},
				{Slug: "w4", Tasks: map[string]string{"s4": "task-b"}, Live: map[string]string{"s4": "unknown"}},
			}}

			gomega.Expect(parsed.DueTaskRows()).To(gomega.Equal([]DueParkTask{
				{Task: "task-a", Live: ParkLiveYes, Watches: []DueParkWatchRef{
					{Slug: "w1", Session: "s1"},
					{Slug: "w2", Session: "s2"},
				}},
				{Task: "task-b", Live: ParkLiveUnknown, Watches: []DueParkWatchRef{
					{Slug: "w3", Session: "s3"},
					{Slug: "w4", Session: "s4"},
				}},
			}))
		})

		// ⚠️ An absent or unrecognised word reads unknown, never no: only a
		// positive no authorises a resume.
		ginkgo.It("reads an absent or unrecognised liveness word as unknown", func() {
			parsed := ParkEventDue{Due: []ParkEventWatch{
				{Slug: "w1", Tasks: map[string]string{"s1": "task-a"}},
				{Slug: "w2", Tasks: map[string]string{"s2": "task-b"}, Live: map[string]string{"s2": "maybe"}},
			}}

			gomega.Expect(parsed.DueTaskRows()).To(gomega.Equal([]DueParkTask{
				{Task: "task-a", Live: ParkLiveUnknown, Watches: []DueParkWatchRef{{Slug: "w1", Session: "s1"}}},
				{Task: "task-b", Live: ParkLiveUnknown, Watches: []DueParkWatchRef{{Slug: "w2", Session: "s2"}}},
			}))
		})

		// ⚠️ A task can be carried by several watches (several sessions parked on
		// the same task); the tick re-parks each on its own slug, so the due read
		// must carry every watch's slug — sorted, and one ref per watch even when
		// several of its member sessions name the task.
		ginkgo.It("exposes each carrying watch's slug and a member session, sorted by slug", func() {
			parsed := ParkEventDue{Due: []ParkEventWatch{
				{Slug: "z-watch", Tasks: map[string]string{"s9": "task-a"}, Live: map[string]string{"s9": "no"}},
				{Slug: "a-watch", Tasks: map[string]string{"s2": "task-a", "s1": "task-a"}, Live: map[string]string{"s1": "no", "s2": "no"}},
			}}

			gomega.Expect(parsed.DueTaskRows()).To(gomega.Equal([]DueParkTask{
				{Task: "task-a", Live: ParkLiveNo, Watches: []DueParkWatchRef{
					{Slug: "a-watch", Session: "s1"},
					{Slug: "z-watch", Session: "s9"},
				}},
			}))
		})

		ginkgo.It("returns nothing when no watch is due", func() {
			gomega.Expect(ParkEventDue{Store: "readable"}.DueTaskRows()).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("NewParkEventDue", func() {
		runner := func(output string, code int, err error) KeepaliveScriptRunner {
			return func(context.Context, ...string) (string, int, error) { return output, code, err }
		}

		ginkgo.It("names every task a due watch carries", func() {
			output := `{"store":"readable","reason":"","due":[{"slug":"x","tasks":{"s1":"my-task"},"sessions":["s1"],"live":{"s1":"no"}}]}`

			tasks, err := NewParkEventDue(runner(output, 0, nil))(ctx)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(tasks).To(gomega.Equal([]DueParkTask{
				{Task: "my-task", Live: ParkLiveNo, Watches: []DueParkWatchRef{{Slug: "x", Session: "s1"}}},
			}))
		})

		// ⚠️ Every due task, not just the first: the procedure skips a gated task
		// and acts on the next, so a single-name read would stall the whole leg.
		ginkgo.It("returns every due task, sorted", func() {
			output := `{"store":"readable","reason":"","due":[` +
				`{"slug":"a","tasks":{"s1":"task-b"},"sessions":["s1"],"live":{"s1":"no"}},` +
				`{"slug":"b","tasks":{"s2":"task-a"},"sessions":["s2"],"live":{"s2":"yes"}}]}`

			tasks, err := NewParkEventDue(runner(output, 0, nil))(ctx)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(tasks).To(gomega.Equal([]DueParkTask{
				{Task: "task-a", Live: ParkLiveYes, Watches: []DueParkWatchRef{{Slug: "b", Session: "s2"}}},
				{Task: "task-b", Live: ParkLiveNo, Watches: []DueParkWatchRef{{Slug: "a", Session: "s1"}}},
			}))
		})

		// ⚠️ Absent and readable-but-empty both license nothing, so both are a
		// quiet tick — but the two are different facts and neither is an error.
		ginkgo.It("reports nothing due for an absent store", func() {
			output := `{"store":"absent","reason":"store dir missing","due":[]}`

			tasks, err := NewParkEventDue(runner(output, 0, nil))(ctx)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(tasks).To(gomega.BeEmpty())
		})

		// ⚠️ An UNREADABLE store is not a fleet with nothing parked.
		ginkgo.It("errors when the store could not be read", func() {
			output := `{"store":"unreadable","reason":"permission denied","due":[]}`

			_, err := NewParkEventDue(runner(output, 0, nil))(ctx)

			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("surfaces unparseable output rather than reporting nothing due", func() {
			_, err := NewParkEventDue(runner("no park watches due", 0, nil))(ctx)

			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("surfaces a non-zero exit", func() {
			_, err := NewParkEventDue(runner("", 2, nil))(ctx)

			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("surfaces a runner failure", func() {
			_, err := NewParkEventDue(runner("", -1, errors.New(ctx, "script missing")))(ctx)

			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("refuses an adapter wired without a runner", func() {
			_, err := NewParkEventDue(nil)(ctx)

			gomega.Expect(err).To(gomega.HaveOccurred())
		})
	})
})
