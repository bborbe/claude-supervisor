// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

var _ = ginkgo.Describe("DueParkWatchProcedure re-park", func() {
	ctx := context.Background()

	ginkgo.It("re-parks every due watch that carries the resumed task on its own slug", func() {
		resumed := &[]string{}
		reparked := &[][]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{
					Task: "my-task",
					Live: ParkLiveNo,
					Watches: []DueParkWatchRef{
						{Slug: "watch-a", Session: "s1"},
						{Slug: "watch-b", Session: "s2"},
					},
				}}, nil
			},
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
			Repark: func(_ context.Context, slug string, session string, task string) error {
				*reparked = append(*reparked, []string{slug, session, task})
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"my-task"}))
		gomega.Expect(*reparked).To(gomega.Equal([][]string{
			{"watch-a", "s1", "my-task"},
			{"watch-b", "s2", "my-task"},
		}))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultResumed,
			SessionID: "my-task",
			Count:     1,
			Reparked:  []string{"watch-a", "watch-b"},
		}))
	})

	// ⚠️ A failed re-park is logged, never swallowed: the resume has happened
	// and the watch stays due for the next tick, and the log line is the only
	// record of why.
	ginkgo.It("logs a failed re-park and keeps the resume", func() {
		resumed := &[]string{}
		lines := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{
					Task: "my-task",
					Live: ParkLiveNo,
					Watches: []DueParkWatchRef{
						{Slug: "watch-a", Session: "s1"},
						{Slug: "watch-b", Session: "s2"},
					},
				}}, nil
			},
			Resume: func(_ context.Context, task string) error {
				*resumed = append(*resumed, task)
				return nil
			},
			Repark: func(_ context.Context, slug string, _ string, _ string) error {
				if slug == "watch-b" {
					return errors.New(ctx, "register exited 2")
				}
				return nil
			},
			Logf: func(format string, args ...any) {
				*lines = append(*lines, fmt.Sprintf(format, args...))
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(*resumed).To(gomega.Equal([]string{"my-task"}))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultResumed))
		gomega.Expect(effect.Reparked).To(gomega.Equal([]string{"watch-a"}))
		gomega.Expect(*lines).To(gomega.HaveLen(2))
		gomega.Expect((*lines)[1]).To(gomega.ContainSubstring("watch-b"))
		gomega.Expect((*lines)[1]).To(gomega.ContainSubstring("failed"))
	})

	// ⚠️ A failed re-park leaves the watch due; the next tick's open decides the
	// row is already live and starts no session (`not-opened-live`). That is not
	// a resume failure: the watch is re-parked there, so it leaves the due set
	// instead of erroring every tick for as long as the session lives.
	ginkgo.It("re-parks the watch when the open refuses the resume as already live", func() {
		reparked := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{
					Task:    "my-task",
					Live:    ParkLiveNo,
					Watches: []DueParkWatchRef{{Slug: "watch-a", Session: "s1"}},
				}}, nil
			},
			Resume: func(context.Context, string) error {
				return &OpenRefusedError{Reason: "not-opened-live", Message: "a session is already live for the row"}
			},
			Repark: func(_ context.Context, slug string, _ string, _ string) error {
				*reparked = append(*reparked, slug)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect).To(gomega.Equal(KeepaliveEffect{
			Result:    KeepaliveResultSkipped,
			SessionID: "my-task",
			Reason:    "live",
			Reparked:  []string{"watch-a"},
		}))
		gomega.Expect(*reparked).To(gomega.Equal([]string{"watch-a"}))
	})

	ginkgo.It("still errors on a resume refusal that is not already-live", func() {
		reparked := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{
					Task:    "my-task",
					Live:    ParkLiveNo,
					Watches: []DueParkWatchRef{{Slug: "watch-a", Session: "s1"}},
				}}, nil
			},
			Resume: func(context.Context, string) error {
				return &OpenRefusedError{Reason: "parked", Message: "row is parked"}
			},
			Repark: func(_ context.Context, slug string, _ string, _ string) error {
				*reparked = append(*reparked, slug)
				return nil
			},
		}

		_, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(*reparked).To(gomega.BeEmpty())
	})

	ginkgo.It("does not re-park when the resume fails", func() {
		reparked := &[]string{}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) {
				return []DueParkTask{{
					Task:    "my-task",
					Live:    ParkLiveNo,
					Watches: []DueParkWatchRef{{Slug: "watch-a", Session: "s1"}},
				}}, nil
			},
			Resume: func(context.Context, string) error { return errors.New(ctx, "open refused") },
			Repark: func(_ context.Context, slug string, _ string, _ string) error {
				*reparked = append(*reparked, slug)
				return nil
			},
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(effect.Reparked).To(gomega.BeEmpty())
		gomega.Expect(*reparked).To(gomega.BeEmpty())
	})

	// ⚠️ The tick resumes a batch of up to three tasks and reports ONE effect;
	// every resumed task's re-parked slugs ride on that line.
	ginkgo.It("accumulates the re-parked slugs across the resumed batch", func() {
		rows := make([]DueParkTask, 0, 10)
		for i := range 10 {
			rows = append(rows, DueParkTask{
				Task:    "t" + string(rune('0'+i)),
				Live:    ParkLiveNo,
				Watches: []DueParkWatchRef{{Slug: "watch-t" + string(rune('0'+i)), Session: "s" + string(rune('0'+i))}},
			})
		}
		procedure := &DueParkWatchProcedure{
			DueTasks: func(context.Context) ([]DueParkTask, error) { return rows, nil },
			Resume:   func(context.Context, string) error { return nil },
			Repark:   func(context.Context, string, string, string) error { return nil },
		}

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Count).To(gomega.Equal(3))
		gomega.Expect(effect.Reparked).To(gomega.Equal([]string{"watch-t0", "watch-t1", "watch-t2"}))
	})

	ginkgo.It("renders the re-parked slugs on the tick's own line", func() {
		lines := []string{}
		job := &KeepaliveJob{
			Procedures: []KeepaliveProcedure{&DueParkWatchProcedure{
				DueTasks: func(context.Context) ([]DueParkTask, error) {
					return []DueParkTask{{
						Task: "my-task",
						Live: ParkLiveNo,
						Watches: []DueParkWatchRef{
							{Slug: "watch-a", Session: "s1"},
							{Slug: "watch-b", Session: "s2"},
						},
					}}, nil
				},
				Resume: func(context.Context, string) error { return nil },
				Repark: func(context.Context, string, string, string) error { return nil },
			}},
			Logf: func(line string) { lines = append(lines, line) },
		}

		job.TickAndLog(ctx)

		gomega.Expect(lines).To(gomega.Equal([]string{
			"job=keepalive action=due-park-watch result=resumed id=my-task count=1 repark=watch-a,watch-b",
		}))
	})

	ginkgo.It("renders the re-parked slug on the already-live skip's line", func() {
		lines := []string{}
		job := &KeepaliveJob{
			Procedures: []KeepaliveProcedure{&DueParkWatchProcedure{
				DueTasks: func(context.Context) ([]DueParkTask, error) {
					return []DueParkTask{{
						Task:    "my-task",
						Live:    ParkLiveNo,
						Watches: []DueParkWatchRef{{Slug: "watch-a", Session: "s1"}},
					}}, nil
				},
				Resume: func(context.Context, string) error {
					return &OpenRefusedError{Reason: "not-opened-live", Message: "a session is already live for the row"}
				},
				Repark: func(context.Context, string, string, string) error { return nil },
			}},
			Logf: func(line string) { lines = append(lines, line) },
		}

		job.TickAndLog(ctx)

		gomega.Expect(lines).To(gomega.Equal([]string{
			"job=keepalive action=due-park-watch result=skipped id=my-task reason=live repark=watch-a",
		}))
	})
})

// ⚠️ The whole leg over a real watch store in a temp `PARK_EVENT_STATE_DIR`:
// the tick reads `due --json`, resumes, and the `register --repark` call moves
// the watch's `recheck_at` forward and increments `repark_count` by exactly 1,
// so a subsequent `due --json` no longer lists the watch.
var _ = ginkgo.Describe("DueParkWatchProcedure re-park over a fixture watch store", func() {
	ctx := context.Background()

	ginkgo.It("moves recheck_at forward, increments repark_count by 1, and leaves the due set", func() {
		now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.FixedZone("CET", 3600))
		event := "rad-kultur opens tue 13:00"
		slug, slugErr := parkevent.Slugify(event)
		gomega.Expect(slugErr).NotTo(gomega.HaveOccurred())
		storeDir := ginkgo.GinkgoT().TempDir()
		record := parkevent.Watch{
			Event:       event,
			Slug:        slug,
			RecheckAt:   "2026-11-25T14:00:00+01:00",
			CreatedAt:   "2026-11-20T10:00:00+01:00",
			Sessions:    []string{"s1"},
			Tasks:       map[string]string{"s1": "my-task"},
			ReparkCount: 0,
		}
		encoded, marshalErr := json.MarshalIndent(record, "", "  ")
		gomega.Expect(marshalErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(
			filepath.Join(storeDir, slug+".json"), append(encoded, '\n'), 0o644,
		)).To(gomega.Succeed())

		taskPage := filepath.Join(ginkgo.GinkgoT().TempDir(), "my-task.md")
		gomega.Expect(os.WriteFile(taskPage, []byte("# my-task\n\n# Progress\n"), 0o644)).To(gomega.Succeed())
		vaultCLI := func(_ context.Context, args ...string) (string, string, int, error) {
			if len(args) >= 2 && args[0] == "task" && args[1] == "show" {
				payload, _ := json.Marshal(map[string]string{"file_path": taskPage})
				return string(payload), "", 0, nil
			}
			return "", "", 0, nil
		}
		deps := &parkevent.Deps{
			Now:      func() time.Time { return now },
			Store:    &parkevent.Store{Dir: storeDir},
			Liveness: func(context.Context, string) string { return ParkLiveNo },
			VaultCLI: vaultCLI,
		}
		run := parkevent.ScriptRunner(deps)
		recheck := func() string { return parkevent.Iso(now.Add(time.Duration(parkevent.ThresholdSeconds) * time.Second)) }
		procedure := &DueParkWatchProcedure{
			DueTasks: NewParkEventDue(run),
			Resume:   func(context.Context, string) error { return nil },
			Repark: NewParkEventRepark(run, recheck, func(context.Context, string) (string, error) {
				return "test-vault", nil
			}),
		}

		dueBefore := readDueTasks(ctx, run)
		gomega.Expect(dueBefore).To(gomega.HaveLen(1))
		gomega.Expect(dueBefore[0].Task).To(gomega.Equal("my-task"))
		gomega.Expect(dueBefore[0].Watches).To(gomega.Equal([]DueParkWatchRef{{Slug: slug, Session: "s1"}}))

		effect, err := procedure.Run(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(effect.Result).To(gomega.Equal(KeepaliveResultResumed))
		gomega.Expect(effect.Reparked).To(gomega.Equal([]string{slug}))

		after := readWatchRecord(filepath.Join(storeDir, slug+".json"))
		gomega.Expect(after.RecheckAt).To(gomega.Equal("2026-12-16T10:15:00+01:00"))
		gomega.Expect(after.ReparkCount).To(gomega.Equal(1))
		gomega.Expect(after.Sessions).To(gomega.Equal([]string{"s1"}))

		gomega.Expect(readDueTasks(ctx, run)).To(gomega.BeEmpty())
	})
})

func readWatchRecord(path string) parkevent.Watch {
	payload, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var record parkevent.Watch
	gomega.Expect(json.Unmarshal(payload, &record)).To(gomega.Succeed())
	return record
}

func readDueTasks(ctx context.Context, run KeepaliveScriptRunner) []DueParkTask {
	output, code, err := run(ctx, "due", "--json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(code).To(gomega.Equal(0))
	var parsed ParkEventDue
	gomega.Expect(json.Unmarshal([]byte(output), &parsed)).To(gomega.Succeed())
	gomega.Expect(parsed.Store).To(gomega.Equal("readable"))
	return parsed.DueTaskRows()
}
