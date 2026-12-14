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

	// The shared fixture carries a terminal task, a blocked one, a parked one, a
	// deferred one, a declared wait, a multi-goal task, a goal with members, a
	// topic, a page with no frontmatter and a page whose `# Progress` fingerprint
	// is non-zero. It does NOT carry a flagged task or a task whose own body has
	// checkboxes — the separate `parity-fields` fixture below does, because those
	// two fields would otherwise be vacuous on both paths and a port that dropped
	// them would still diff to empty.
	ginkgo.It("produces the same rows for a topic", func() {
		vault := fixtureVault()
		members, err := declaredMembersFromFile(filepath.Join(vault, "23 Topics", "Parity Topic.md"))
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

	ginkgo.It("keeps a blocker that sits outside the subject's tracked set unmet", func() { // BlockerStatuses is vault-wide on purpose: a blocker may sit outside this
		// topic's set, and a port that reused the tracked set as the status map
		// would read every outside blocker as missing. The fixture's blocked task
		// names a blocker that is not one of the topic's members.
		vault := fixtureVault()
		members, err := declaredMembersFromFile(filepath.Join(vault, "23 Topics", "Parity Topic.md"))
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

var _ = ginkgo.Describe("the fields a vacuous fixture cannot test", func() {
	ctx := context.Background()

	// `parity-fields` exists because the shared fixture carries neither a flagged
	// task nor a task whose own body holds checkboxes. On that fixture
	// `OperatorFlagged` is false and `Met` is "—" on BOTH readers, so a port that
	// dropped either field from the map path would diff to empty — the vacuous
	// pass this fixture exists to remove.
	fieldsVault := func() string {
		return filepath.Join("..", "..", "testdata", "sweepgate", "parity-fields")
	}

	ginkgo.It("agrees on the operator flag", func() {
		vault := fieldsVault()
		fromText, err := ResolveTracked(ctx, diskTaskSource{}, vault, []string{"Field Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fromIndex, err := ResolveTracked(ctx, yamlTaskSource{}, vault, []string{"Field Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		flagged := 0
		for _, task := range fromText {
			if task.OperatorFlagged {
				flagged++
			}
		}
		gomega.Expect(flagged).To(gomega.Equal(1),
			"the fixture must carry exactly one flagged task, or this test is vacuous")
		gomega.Expect(rowKeys(fromIndex)).To(gomega.Equal(rowKeys(fromText)),
			"the index reader must carry flag and flag_set_by, not just the text reader")
	})

	ginkgo.It("agrees on a task's own checkbox tally, struck rows excluded", func() {
		vault := fieldsVault()
		fromText, err := ResolveTracked(ctx, diskTaskSource{}, vault, []string{"Field Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		fromIndex, err := ResolveTracked(ctx, yamlTaskSource{}, vault, []string{"Field Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		met := map[string]string{}
		for _, task := range fromText {
			met[task.Name] = task.Met
		}
		gomega.Expect(met["Checkbox Task"]).To(gomega.Equal("1/2"),
			"one ticked and one unticked box count; the struck row does not")
		gomega.Expect(rowKeys(fromIndex)).To(gomega.Equal(rowKeys(fromText)),
			"the index reader must carry met, not just the text reader")
	})
})

var _ = ginkgo.Describe("the source is authoritative, not the disk", func() {
	ctx := context.Background()

	// SC1's greps cannot see a read whose path arrives as a parameter, so this is
	// the behavioural half: the fixture page on disk says `next`, the source says
	// `completed`, and the row must read `completed`. A residual disk read returns
	// the disk's answer and fails here — which is the only thing that can catch it,
	// because the bytes are otherwise identical and the row diff is empty.
	ginkgo.It("answers from the source when the source and the disk disagree", func() {
		vault := fixtureVault()
		shallow := Task{
			ID:     "disagree",
			Name:   "Next Task",
			Status: "completed",
			Goals:  []string{"Parity Goal"},
		}
		source := &stubTaskSource{
			rows: []Task{shallow},
			pages: map[string]TaskPage{
				"disagree": {
					Frontmatter: map[string]any{
						"status": "completed",
						"phase":  "done",
						"goals":  []any{"[[Parity Goal]]"},
					},
					Body: "---\n---\n",
				},
			},
		}

		// Precondition: the disk really does say something else, so a disk read is
		// observable rather than merely possible.
		onDisk, ok, err := ReadTask(ctx, filepath.Join(vault, "25 Tasks", "Next Task.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(onDisk.Status).To(gomega.Equal("next"),
			"the fixture page must disagree with the source for this test to mean anything")

		tracked, err := ResolveTracked(ctx, source, vault, []string{"Parity Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(tracked).To(gomega.HaveLen(1))
		gomega.Expect(tracked[0].Status).To(gomega.Equal("completed"),
			"the source's answer must win; a disk read would return `next`")
		gomega.Expect(tracked[0].Phase).To(gomega.Equal("done"))
	})
})

var _ = ginkgo.Describe("a list row that carries the body-derived fields costs no fetch", func() {
	ctx := context.Background()

	// This is the consumer half of the list-projection change: when the index
	// serves progress_hash and met on the list, the sweep must stop asking for
	// each page. The assertion is `pageCalls == 0` rather than a timing, because a
	// fetch that is merely fast still multiplies by the tracked-set size — 195
	// requests for `Echo Sky Run` — and that is what SC4 measures.
	ginkgo.It("makes zero page calls and still carries the fields", func() {
		source := &stubTaskSource{
			rows: []Task{{
				ID:           "a",
				Name:         "Next Task",
				Status:       "in_progress",
				Goals:        []string{"Parity Goal"},
				ProgressHash: "abc123",
				Met:          "1/2",
				DeclaredWait: "external CI pipeline",
				BodyDerived:  true,
			}},
		}

		tracked, err := ResolveTracked(ctx, source, fixtureVault(), []string{"Parity Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(source.pageCalls).To(gomega.Equal(0),
			"a complete list row must not cost a body fetch")
		gomega.Expect(tracked).To(gomega.HaveLen(1))
		gomega.Expect(tracked[0].ProgressHash).To(gomega.Equal("abc123"))
		gomega.Expect(tracked[0].Met).To(gomega.Equal("1/2"))
		gomega.Expect(tracked[0].DeclaredWait).To(gomega.Equal("external CI pipeline"))
	})

	ginkgo.It("still fetches when the index serves neither field", func() {
		// The other direction: an index that predates the fields must keep the
		// per-row fetch, or the rows arrive with a blank hash and a blank `met` and
		// the stuck rule reads an empty fingerprint as "no progress".
		source := &stubTaskSource{
			rows: []Task{{
				ID:     "a",
				Name:   "Next Task",
				Status: "in_progress",
				Goals:  []string{"Parity Goal"},
			}},
			pages: map[string]TaskPage{
				"a": {
					Frontmatter: map[string]any{"status": "in_progress", "goals": []any{"[[Parity Goal]]"}},
					Body:        "---\n---\n\n# Success Criteria\n\n- [x] done\n",
				},
			},
		}

		tracked, err := ResolveTracked(ctx, source, fixtureVault(), []string{"Parity Goal"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(source.pageCalls).To(gomega.Equal(1),
			"an incomplete row must still be fetched")
		gomega.Expect(tracked).To(gomega.HaveLen(1))
		gomega.Expect(tracked[0].Met).To(gomega.Equal("1/1"))
	})
})
