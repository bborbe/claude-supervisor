// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	yaml "go.yaml.in/yaml/v3"
)

// yamlTaskSource is a TaskSource that serves a page's frontmatter as a DECODED
// YAML map, the way vault-api's record endpoint does.
//
// It is the parity oracle: the same fixture pages, read once by the text parser
// and once through this source, must produce the same Task rows. A fake that
// merely echoed the text parser's own output would prove nothing — this one goes
// through a real YAML decode, so a field the map path forgets shows up as a diff
// rather than as agreement.
type yamlTaskSource struct{}

func (yamlTaskSource) ListTasks(ctx context.Context, vault string) ([]Task, error) {
	return diskTaskSource{}.ListTasks(ctx, vault)
}

func (yamlTaskSource) TaskByID(_ context.Context, _ string, shallow Task) (Task, bool, error) {
	raw, err := os.ReadFile(shallow.ID)
	if err != nil {
		return Task{}, false, nil
	}
	frontmatter, body, ok := splitPage(string(raw))
	if !ok {
		return Task{}, false, nil
	}
	var decoded map[string]any
	if err := yaml.Unmarshal([]byte(frontmatter), &decoded); err != nil {
		return Task{}, false, nil
	}
	return TaskFromPage(shallow.Name, decoded, body, shallow.Mtime), true, nil
}

// splitPage returns the page's frontmatter block (without its delimiters) and its
// body, which is the split the record endpoint serves.
func splitPage(text string) (frontmatter, body string, ok bool) {
	trimmed := strings.TrimPrefix(text, "---\n")
	if trimmed == text {
		return "", "", false
	}
	end := strings.Index(trimmed, "\n---\n")
	if end < 0 {
		return "", "", false
	}
	return trimmed[:end+1], trimmed[end+len("\n---\n"):], true
}

// taskRowKey is the comparable projection of one Task — the closed set SC2 names.
//
// ⚠️ Liveness, Stuck and InFlight are excluded and nothing else may be added to
// that exclusion: those three are computed from live state (state dirs, the
// session registry), not from the vault, so a frozen snapshot cannot pin them.
func taskRowKey(task Task) string {
	ids := append([]string(nil), task.SessionIDs...)
	goals := append([]string(nil), task.Goals...)
	blocked := append([]string(nil), task.BlockedBy...)
	unmet := append([]string(nil), task.BlockedByUnmet...)
	return strings.Join([]string{
		task.Name,
		task.Status,
		task.Phase,
		boolText(task.OperatorFlagged),
		task.Role,
		task.Mode,
		strings.Join(ids, ","),
		strings.Join(goals, ","),
		strings.Join(blocked, ","),
		task.DeferDate,
		task.DeclaredWait,
		task.ProgressHash,
		task.Met,
		boolText(task.ExternalWait),
		boolText(task.DeclaredWaitActive),
		boolText(task.UnregisteredPark),
		boolText(task.FeedGate),
		boolText(task.BlockedUpstream),
		strings.Join(unmet, ","),
		task.Mtime.UTC().Format(time.RFC3339),
	}, "\x1f")
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// rowKeys maps a tracked set to its comparable projection.
func rowKeys(tasks []Task) []string {
	keys := make([]string, 0, len(tasks))
	for _, task := range tasks {
		keys = append(keys, taskRowKey(task))
	}
	return keys
}

var _ = ginkgo.Describe("task-row parity between the text reader and the index reader", func() {
	ctx := context.Background()

	// The fixture carries every case the criterion names: a terminal task, a
	// blocked one, a parked one, a flagged one, a deferred one, a declared wait,
	// a goal with members, a topic, and pages with and without frontmatter.
	ginkgo.It("produces the same rows for a topic", func() {
		vault := fixtureVault()
		members, err := DeclaredMembers(filepath.Join(vault, "23 Topics", "Parity Topic.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(members).NotTo(gomega.BeEmpty(), "the fixture topic must declare members")

		fromText, err := ResolveTracked(ctx, diskTaskSource{}, vault, members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fromIndex, err := ResolveTracked(ctx, yamlTaskSource{}, vault, members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(rowKeys(fromIndex)).To(gomega.Equal(rowKeys(fromText)),
			"a field the index reader loses shows up here as a diff, not as agreement")
	})

	ginkgo.It("produces the same rows for a goal", func() {
		vault := fixtureVault()
		fromText, err := ResolveTracked(ctx, diskTaskSource{}, vault, []string{"Parity Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fromIndex, err := ResolveTracked(ctx, yamlTaskSource{}, vault, []string{"Parity Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(rowKeys(fromIndex)).To(gomega.Equal(rowKeys(fromText)))
	})

	ginkgo.It("keeps a blocker that sits outside the subject's tracked set unmet", func() {
		// BlockerStatuses is vault-wide on purpose: a blocker may sit outside this
		// topic's set, and a port that reused the tracked set as the status map
		// would read every outside blocker as missing. The fixture's blocked task
		// names a blocker that is not one of the topic's members.
		vault := fixtureVault()
		members, err := DeclaredMembers(filepath.Join(vault, "23 Topics", "Parity Topic.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		tracked, err := ResolveTracked(ctx, diskTaskSource{}, vault, members)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		statuses, err := BlockerStatuses(ctx, diskTaskSource{}, vault)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ApplyBlockedUpstream(tracked, statuses)

		blocked := 0
		for _, task := range tracked {
			if task.BlockedUpstream {
				blocked++
				gomega.Expect(task.BlockedByUnmet).NotTo(gomega.BeEmpty())
			}
		}
		gomega.Expect(blocked).To(gomega.BeNumerically(">", 0),
			"the fixture must carry a task whose blocker is outside the tracked set")
	})
})

var _ = ginkgo.Describe("an unreachable task source fails the tick closed", func() {
	ctx := context.Background()

	ginkgo.It("skips the tick, renders no frame and names the error", func() {
		cfg := withDiskSources(prepareConfig())
		cfg.Tasks = &stubTaskSource{err: ErrNoTaskSource}

		var stdout, stderr bytes.Buffer
		exit := Tick(ctx, cfg, NewSharedReads(cfg.Tasks), &stdout, &stderr, nil)

		gomega.Expect(exit).To(gomega.Equal(ExitFailed))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("fail-open"),
			"a silent skip would read as a quiet vault")
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring(ErrNoTaskSource.Error()),
			"the skip must name the error it skipped on")
		gomega.Expect(stdout.String()).To(gomega.BeEmpty(), "no frame may be rendered")

		tickPath, err := TickPath(ctx, cfg, cfg.Subject)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, statErr := os.Stat(tickPath)
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue(),
			"a skipped tick writes no tick file")
	})
})

var _ = ginkgo.Describe("index staleness is a decided tolerance", func() {
	ctx := context.Background()

	ginkgo.It("produces identical rows at index ages 0 and 120", func() {
		// The age is an INPUT the fake controls, so this needs no vault-api restart
		// and no aged fixture on disk. It is stated over the Task ROWS, not the
		// rendered frame: SC2 established the frame is not a stable oracle.
		rows := func(age int) []string {
			source := &stubTaskSource{
				rows: []Task{
					{ID: "a", Name: "A Task", Status: "in_progress", Phase: "execution"},
					{ID: "b", Name: "B Task", Status: "completed", Phase: "done"},
				},
				pages: map[string]TaskPage{
					"a": {Frontmatter: map[string]any{"status": "in_progress", "phase": "execution"}, Body: "---\n---\n\n# Progress\n"},
					"b": {Frontmatter: map[string]any{"status": "completed", "phase": "done"}, Body: "---\n---\n"},
				},
			}
			source.indexAgeSeconds = age
			tasks, err := ResolveTracked(ctx, source, fixtureVault(), []string{"A Task", "B Task"})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			return rowKeys(tasks)
		}
		gomega.Expect(rows(120)).To(gomega.Equal(rows(0)))
	})
})
