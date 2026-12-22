// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stalledtabs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestStalledTabs(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "stalledtabs suite")
}

// parityRound is one captured round: what the leg printed, its exit code, and the
// argv of every child process it spawned.
type parityRound struct {
	Code  int          `json:"code"`
	Lines []string     `json:"lines"`
	Calls []parityCall `json:"calls"`
}

// parityCall is one child-process invocation, in the shape `sys.argv[1:]` had.
type parityCall struct {
	Script string   `json:"script"`
	Argv   []string `json:"argv"`
}

// parityFixture is the captured matrix, one entry per scenario.
type parityFixture map[string][]parityRound

// roundSpec is the per-round control the capture script applied.
type roundSpec struct {
	control      map[string]any
	stallCount   int
	touch        bool
	corruptState bool
	badCounter   bool
	removeHolds  bool
}

const (
	paritySID  = "11111111-2222-3333-4444-555555555555"
	parityTask = "A Stalled Task"
)

// scenarioRounds mirrors capture-parity.py's SCENARIOS table. It is duplicated on
// purpose: the fixture pins the OUTPUT, this pins the INPUT, and a drift between
// them fails loudly instead of silently shrinking the matrix.
func scenarioRounds() map[string][]roundSpec {
	restartSpec := func(dry, real map[string]any) map[string]any {
		return map[string]any{"dry": dry, "real": real}
	}
	restart := func(dry, real map[string]any) map[string]any {
		return map[string]any{"restart": restartSpec(dry, real)}
	}
	base := func() map[string]any {
		control := restart(
			map[string]any{"rc": 1.0, "out": []any{"busy-target", "status is busy"}},
			map[string]any{"rc": 0.0, "out": []any{
				"🔄 restart-worker · session 11111111 · pid 42 · 'A Stalled Task'",
				"   ✅ killed pid 42; started a FRESH session (not 11111111) in a new tab (pane 9)",
			}},
		)
		// The capture script's DEFAULT_CONTROL carries these too; omitting them
		// here would make every scenario read as `held` (rc 0) instead of clear.
		control["post_id"] = "item-1"
		control["poll"] = "OPEN"
		control["hold_rc"] = 1.0
		return control
	}
	with := func(over map[string]any) map[string]any {
		control := base()
		for key, value := range over {
			control[key] = value
		}
		return control
	}
	round := func(control map[string]any) roundSpec {
		return roundSpec{control: control, stallCount: 2}
	}
	return map[string][]roundSpec{
		"below-threshold": {{control: base(), stallCount: 1}},
		"held": {round(with(map[string]any{
			"hold_rc": 0.0, "hold_reason": "operator hold"}))},
		"hold-unknown": {round(with(map[string]any{
			"hold_rc": 2.0, "hold_reason": ""}))},
		"missing-hold-probe": {{
			control: base(), stallCount: 2, removeHolds: true}},
		"other-refusal-token": {round(with(map[string]any{"restart": restartSpec(
			map[string]any{"rc": 1.0, "out": []any{"stale-load-path", "nothing newer"}},
			map[string]any{"rc": 0.0, "out": []any{"unused"}})}))},
		"cleared-stall": {round(with(map[string]any{"restart": restartSpec(
			map[string]any{"rc": 0.0, "out": []any{"   ✅ would kill the pid"}},
			map[string]any{"rc": 0.0, "out": []any{"unused"}})}))},
		"unanswered-card": {round(base()), round(base())},
		"answered-restart": {
			round(base()),
			round(with(map[string]any{"poll": "ANSWERED: option: restart it"})),
		},
		"answered-leave-it": {
			round(base()),
			round(with(map[string]any{"poll": "ANSWERED: option: leave it"})),
			round(with(map[string]any{"poll": "ANSWERED: option: leave it"})),
		},
		"declined": {
			round(base()),
			round(with(map[string]any{"poll": "DECLINED"})),
			round(with(map[string]any{"poll": "DECLINED"})),
		},
		"failed-post":         {round(with(map[string]any{"post_rc": 1.0}))},
		"corrupt-state":       {{control: base(), stallCount: 2, corruptState: true}},
		"wrong-typed-counter": {{control: base(), stallCount: 2, badCounter: true}},
		"cap": {
			round(base()),
			round(with(map[string]any{"poll": "ANSWERED: option: restart it"})),
			round(with(map[string]any{"poll": "ANSWERED: option: restart it", "post_id": "item-2"})),
			round(with(map[string]any{"poll": "ANSWERED: option: restart it", "post_id": "item-3"})),
			round(with(map[string]any{"poll": "ANSWERED: option: restart it", "post_id": "item-4"})),
			round(with(map[string]any{"poll": "ANSWERED: option: restart it", "post_id": "item-5"})),
			round(with(map[string]any{"poll": "ANSWERED: option: restart it", "post_id": "item-6"})),
		},
	}
}

// fakeWorld is the child-process seam, reproducing the three fake executables the
// capture script wrote.
type fakeWorld struct {
	control map[string]any
	calls   []parityCall
	counter int
}

func (w *fakeWorld) run(
	ctx context.Context, name string, args ...string,
) (string, string, int, error) {
	scriptPath, rest := name, args
	if filepath.Base(name) == "python3" && len(args) > 0 {
		scriptPath, rest = args[0], args[1:]
	}
	switch filepath.Base(scriptPath) {
	case "restart-worker.py":
		key := "real"
		if contains(rest, "--dry-run") {
			key = "dry"
		}
		w.calls = append(w.calls, parityCall{Script: "restart", Argv: rest})
		spec, _ := w.control["restart"].(map[string]any)[key].(map[string]any)
		return strings.Join(stringsOf(spec["out"]), "\n"), "", intOf(spec["rc"]), nil
	case "attention-ask":
		w.calls = append(w.calls, parityCall{Script: "ask", Argv: rest})
		if len(rest) == 0 {
			return "", "", 2, nil
		}
		switch rest[0] {
		case "post":
			if code := intOf(w.control["post_rc"]); code != 0 {
				return "REFUSED: the store would not take it\n", "", code, nil
			}
			w.counter++
			item, _ := w.control["post_id"].(string)
			if item == "" {
				item = fmt.Sprintf("item-%d", w.counter)
			}
			return "ITEM_ID: " + item + "\nPOLL: attention-ask poll " + item + "\n", "", 0, nil
		}
		return "", "", 2, nil
	case "fake-holds.py":
		reason, _ := w.control["hold_reason"].(string)
		return reason + "\n", "", intOf(w.control["hold_rc"]), nil
	default:
		return "", "", 0, fmt.Errorf("unexpected child %q", name)
	}
}

// dryRunRefusal is the in-process restart-worker --dry-run seam: it records the same
// parity call the Python child produced so the captured fixture still compares, while
// production runs the ported guard without spawning anything.
func (w *fakeWorld) dryRunRefusal(_ context.Context, sessionID string) (string, int) {
	w.calls = append(w.calls, parityCall{
		Script: "restart", Argv: []string{sessionID, "--reason", "lapse", "--dry-run"},
	})
	spec, _ := w.control["restart"].(map[string]any)["dry"].(map[string]any)
	return strings.Join(stringsOf(spec["out"]), "\n"), intOf(spec["rc"])
}

// pollCard is the in-process attention-ask poll seam: it records the same parity call
// the Python child produced so the captured fixture still compares, while production
// runs pkg/attentionaskpoll without spawning anything.
func (w *fakeWorld) pollCard(_ context.Context, itemID string) string {
	w.calls = append(w.calls, parityCall{Script: "ask", Argv: []string{"poll", itemID}})
	poll, _ := w.control["poll"].(string)
	if poll == "" {
		poll = "OPEN"
	}
	return poll + "\n"
}

func stringsOf(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		text, _ := item.(string)
		values = append(values, text)
	}
	return values
}

func intOf(value any) int {
	number, ok := value.(float64)
	if !ok {
		return 0
	}
	return int(number)
}

var _ = ginkgo.Describe("the ported leg", func() {
	var (
		fixture  parityFixture
		rounds   map[string][]roundSpec
		root     string
		vault    string
		taskPath string
	)

	ginkgo.BeforeEach(func() {
		raw, err := os.ReadFile(filepath.Join("testdata", "parity.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(json.Unmarshal(raw, &fixture)).To(gomega.Succeed())
		rounds = scenarioRounds()
	})

	// Every captured scenario is replayed against the Go port and must agree on
	// stdout, exit code AND the argv of every child process.
	ginkgo.DescribeTable("matches the Python byte for byte",
		func(name string) {
			specs, present := rounds[name]
			gomega.Expect(present).To(gomega.BeTrue(), "scenario %s has no round spec", name)
			want, present := fixture[name]
			gomega.Expect(present).To(gomega.BeTrue(), "scenario %s is missing from the fixture", name)
			gomega.Expect(specs).To(gomega.HaveLen(len(want)))

			root = ginkgo.GinkgoT().TempDir()
			vault = filepath.Join(root, "vault")
			gomega.Expect(os.MkdirAll(filepath.Join(vault, "25 Tasks"), 0o750)).To(gomega.Succeed())
			taskPath = filepath.Join(vault, "25 Tasks", parityTask+".md")
			gomega.Expect(os.WriteFile(taskPath,
				[]byte("---\nstatus: in_progress\n---\n\n# Summary\n"), 0o600)).To(gomega.Succeed())

			holdsPath := filepath.Join(root, "fake-holds.py")
			gomega.Expect(os.WriteFile(holdsPath, []byte("#!/bin/sh\n"), 0o600)).To(gomega.Succeed())
			restartPath := filepath.Join(root, "restart-worker.py")
			gomega.Expect(os.WriteFile(restartPath, []byte("#!/bin/sh\n"), 0o600)).To(gomega.Succeed())
			askPath := filepath.Join(root, "attention-ask")
			gomega.Expect(os.WriteFile(askPath, []byte("#!/bin/sh\n"), 0o600)).To(gomega.Succeed())

			world := &fakeWorld{control: specs[0].control}
			deps := Deps{
				StateDir:      filepath.Join(root, "state"),
				DryRunRefusal: world.dryRunRefusal,
				AskPath:       askPath,
				Wrapper:       restartPath,
				HoldsCmd:      []string{holdsPath},
				SnapshotPath:  filepath.Join(root, "fleet-snapshot.json"),
				Run:           world.run,
				PollCard:      world.pollCard,
				// Hermetic: the fixture session has no transcript on the real disk
				// and is not in the operator's live registry.
				TranscriptMtime: func(context.Context, string) (*time.Time, error) {
					return nil, nil
				},
				SessionLive: func(context.Context, string) (bool, error) {
					return true, nil
				},
			}

			for index, spec := range specs {
				world.control = spec.control
				world.calls = []parityCall{}
				world.counter = 0
				if spec.removeHolds {
					gomega.Expect(os.Remove(holdsPath)).To(gomega.Succeed())
				}
				if spec.touch {
					gomega.Expect(os.Chtimes(taskPath,
						time.Unix(0, 0), time.Unix(10_000_000_000, 0))).To(gomega.Succeed())
				}
				if index == 0 && spec.corruptState {
					path := statePath(deps, Options{Vault: vault, Task: parityTask, Dir: "25 Tasks"})
					gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
					gomega.Expect(os.WriteFile(path, []byte("{not json"), 0o600)).To(gomega.Succeed())
				}
				if index == 0 && spec.badCounter {
					path := statePath(deps, Options{Vault: vault, Task: parityTask, Dir: "25 Tasks"})
					gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
					gomega.Expect(os.WriteFile(path,
						[]byte(`{"restarts": "two", "consumed": []}`), 0o600)).To(gomega.Succeed())
				}

				var out, errOut strings.Builder
				code := Run(context.Background(), deps, []string{
					"--vault", vault, "--task", parityTask, "--dir", "25 Tasks",
					"--session-id", paritySID,
					"--stall-count", fmt.Sprintf("%d", spec.stallCount),
				}, &out, &errOut)

				gomega.Expect(code).To(gomega.Equal(want[index].Code), "round %d exit code", index)
				gomega.Expect(comparableLines(splitLines(out.String()))).
					To(gomega.Equal(comparableLines(want[index].Lines)), "round %d stdout", index)
				gomega.Expect(world.calls).To(gomega.Equal(want[index].Calls),
					"round %d child invocations", index)
			}
		},
		ginkgo.Entry("below-threshold", "below-threshold"),
		ginkgo.Entry("held", "held"),
		ginkgo.Entry("hold-unknown", "hold-unknown"),
		ginkgo.Entry("missing-hold-probe", "missing-hold-probe"),
		ginkgo.Entry("other-refusal-token", "other-refusal-token"),
		ginkgo.Entry("cleared-stall", "cleared-stall"),
		ginkgo.Entry("unanswered-card", "unanswered-card"),
		ginkgo.Entry("answered-restart", "answered-restart"),
		ginkgo.Entry("answered-leave-it", "answered-leave-it"),
		ginkgo.Entry("declined", "declined"),
		ginkgo.Entry("failed-post", "failed-post"),
		ginkgo.Entry("corrupt-state", "corrupt-state"),
		ginkgo.Entry("wrong-typed-counter", "wrong-typed-counter"),
		ginkgo.Entry("cap", "cap"),
	)
})

var _ = ginkgo.Describe("answerValue", func() {
	ginkgo.It("strips the store's option kind", func() {
		gomega.Expect(answerValue("option: restart it")).To(gomega.Equal("restart it"))
		gomega.Expect(answerValue("option: leave it")).To(gomega.Equal("leave it"))
	})
	ginkgo.It("accepts a bare label", func() {
		gomega.Expect(answerValue("restart it")).To(gomega.Equal("restart it"))
	})
	ginkgo.It("reads an empty answer as empty", func() {
		gomega.Expect(answerValue("")).To(gomega.Equal(""))
		gomega.Expect(answerValue("   ")).To(gomega.Equal(""))
	})
})

var _ = ginkgo.Describe("slugFor", func() {
	ginkgo.It("keeps alphanumerics and folds everything else to a dash", func() {
		gomega.Expect(slugFor("A Stalled Task")).To(gomega.Equal("a-stalled-task"))
	})
	ginkgo.It("falls back to a hash when nothing survives", func() {
		gomega.Expect(slugFor("---")).To(gomega.HaveLen(12))
	})
})

var _ = ginkgo.Describe("the producer line", func() {
	ginkgo.It("reads result=none when the snapshot parses", func() {
		root := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(root, "fleet-snapshot.json")
		gomega.Expect(os.WriteFile(path, []byte(`{"sessions": {}}`), 0o600)).To(gomega.Succeed())
		deps := Deps{SnapshotPath: path, Run: func(
			context.Context, string, ...string,
		) (string, string, int, error) {
			return "", "", 0, nil
		}}
		gomega.Expect(Probe(context.Background(), deps)).To(gomega.Succeed())
		gomega.Expect(ActionLine(nil)).To(gomega.Equal("action=stalled-tabs result=none"))
	})

	// The flip SC2/SC3 demand: with the predicate broken the producer's own line
	// reads `result=error`, and restored it reads `result=none` again.
	ginkgo.It("flips to result=error when the snapshot is broken, then back", func() {
		root := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(root, "fleet-snapshot.json")
		deps := Deps{SnapshotPath: path, Run: func(
			context.Context, string, ...string,
		) (string, string, int, error) {
			return "", "", 0, nil
		}}

		err := Probe(context.Background(), deps)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(ActionLine(err)).To(gomega.HavePrefix("action=stalled-tabs result=error"))

		gomega.Expect(os.WriteFile(path, []byte(`{"sessions": {}}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(ActionLine(Probe(context.Background(), deps))).
			To(gomega.Equal("action=stalled-tabs result=none"))
	})

	ginkgo.It("rejects a snapshot whose sessions is not an object", func() {
		root := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(root, "fleet-snapshot.json")
		gomega.Expect(os.WriteFile(path, []byte(`{"sessions": []}`), 0o600)).To(gomega.Succeed())
		deps := Deps{SnapshotPath: path, Run: func(
			context.Context, string, ...string,
		) (string, string, int, error) {
			return "", "", 0, nil
		}}
		gomega.Expect(Probe(context.Background(), deps)).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("parseArgs", func() {
	ginkgo.It("reads the five flags", func() {
		options, ok := parseArgs([]string{
			"--vault", "/v", "--task", "T", "--dir", "d",
			"--session-id", "s", "--stall-count", "3"})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(options).To(gomega.Equal(Options{
			Vault: "/v", Task: "T", Dir: "d", SessionID: "s", StallCount: 3}))
	})
	ginkgo.It("defaults --dir", func() {
		options, ok := parseArgs([]string{"--vault", "/v", "--task", "T", "--session-id", "s"})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(options.Dir).To(gomega.Equal("25 Tasks"))
	})
	// ⚠️ The tick's old `--dry-run` argument is exactly this case: argparse refused
	// it, and the port must refuse it too rather than silently ignoring it.
	ginkgo.It("refuses an unknown flag", func() {
		_, ok := parseArgs([]string{
			"--vault", "/v", "--task", "T", "--session-id", "s", "--dry-run"})
		gomega.Expect(ok).To(gomega.BeFalse())
	})
	ginkgo.It("refuses a missing required flag", func() {
		_, ok := parseArgs([]string{"--vault", "/v", "--task", "T"})
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

// splitLines is the capture script's `strip().splitlines()`.
func splitLines(output string) []string {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return []string{}
	}
	return strings.Split(trimmed, "\n")
}

// comparableLines masks the one line whose text belongs to the JSON parser rather
// than to the leg. Python words a malformed-JSON error as `Expecting property name
// enclosed in double quotes: line 1 column 2 (char 1)` and Go as `invalid character
// 'n' looking for beginning of object key string`; that message is pass-through
// detail, and the verdict token above it is the contract. Every other line is
// compared byte for byte.
func comparableLines(lines []string) []string {
	masked := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "state unreadable: ") {
			line = "state unreadable: <parser detail>"
		}
		masked = append(masked, line)
	}
	return masked
}
