// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("topic-act-predicate-gate", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "pkg/managerpredispatch/run.go", "package managerpredispatch\n")
		writeFixture(root, "agents/topic-drive-act.md",
			"   - **Gate — ask the frozen-tree predicate for THIS goal, before anything is read.**\n"+
				"     `claude-wrapper manager-predispatch --vault \"<vault-root>\" --subject \"<goal>\" --predicate`\n\n"+
				"     - **exit 0 (`FROZEN`)** — run `--retry-inputs` first; skip the sweep and the drive, report `gated`.\n"+
				"     - **exit 1 (`NOT-FROZEN`)** — run the block as written.\n"+
				"     - **any other exit** — dispatch anyway and say so in the report.\n\n"+
				"   - **Tracked set** — write the set with `--write-tracked`.\n\n"+
				"   - **Sweep** — dispatch `supervisor:goal-sweep-reader` for the goal.\n")
	})

	ginkgo.It("passes when the gate precedes the dispatch and keeps every branch", func() {
		stdout, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"topic-act-predicate-gate ok: pkg/managerpredispatch/run.go exists, " +
				"agents/topic-drive-act.md passes `--predicate` before the " +
				"`supervisor:goal-sweep-reader` dispatch, all 3 branch tokens survive, " +
				"the gate is per `--subject`, it carries no age bound, it names the " +
				"`retry-inputs` check, and the report carries `gated`\n"))
	})

	ginkgo.It("fails when the gate clause names no retry-inputs check", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"   - **Gate — ask the frozen-tree predicate for THIS goal, before anything is read.**\n"+
				"     `claude-wrapper manager-predispatch --vault \"<vault-root>\" --subject \"<goal>\" --predicate`\n\n"+
				"     - **exit 0 (`FROZEN`)** — skip the sweep and the drive, report `gated`.\n"+
				"     - **exit 1 (`NOT-FROZEN`)** — run the block as written.\n"+
				"     - **any other exit** — dispatch anyway and say so in the report.\n\n"+
				"   - **Tracked set** — write the set with `--write-tracked`.\n\n"+
				"   - **Sweep** — dispatch `supervisor:goal-sweep-reader` for the goal.\n")
		_, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("never names the `--retry-inputs` check"))
	})

	ginkgo.It("fails when the gate carries an age bound", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"   - **Gate — ask the frozen-tree predicate for THIS goal, before anything is read.**\n"+
				"     `claude-wrapper manager-predispatch --vault \"<vault-root>\" --subject \"<goal>\" --predicate --max-age-seconds 1800`\n\n"+
				"     - **exit 0 (`FROZEN`)** — skip the sweep, still dispatch the `goal-drive` leg, report `gated`.\n"+
				"     - **exit 1 (`NOT-FROZEN`)** — run the block as written.\n"+
				"     - **any other exit** — dispatch anyway and say so in the report.\n\n"+
				"   - **Tracked set** — write the set with `--write-tracked`.\n\n"+
				"   - **Sweep** — dispatch `supervisor:goal-sweep-reader` for the goal.\n")
		_, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("passes `--max-age-seconds`"))
	})

	ginkgo.It("fails when the Go home is missing even though the mode is named", func() {
		gomega.Expect(
			os.Remove(filepath.Join(root, "pkg", "managerpredispatch", "run.go")),
		).To(gomega.Succeed())
		_, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist"))
	})

	ginkgo.It("fails when the leg saves the digest but never reads it", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"   - **Save** — `claude-wrapper manager-predispatch --vault \"<vault-root>\" --subject \"<goal>\" --save`\n\n"+
				"   - **Sweep** — dispatch `supervisor:goal-sweep-reader` for the goal.\n")
		_, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("never passes `--predicate`"))
	})

	ginkgo.It("fails when the gate is named only after the dispatch it guards", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"   - **Gate — ask the frozen-tree predicate for THIS goal, before anything is read.**\n"+
				"     `claude-wrapper manager-predispatch --vault \"<vault-root>\" --subject \"<goal>\"`\n\n"+
				"   - **Sweep** — dispatch `supervisor:goal-sweep-reader` for the goal.\n\n"+
				"   - `--predicate` runs afterwards; `FROZEN`, `NOT-FROZEN`, dispatch anyway, `gated`.\n")
		_, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("only AFTER it dispatches"))
	})

	ginkgo.It("fails when the fail-open arm is dropped", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"   - **Gate — ask the frozen-tree predicate for THIS goal, before anything is read.**\n"+
				"     `claude-wrapper manager-predispatch --vault \"<vault-root>\" --subject \"<goal>\" --predicate`\n\n"+
				"     - **exit 0 (`FROZEN`)** — skip the sweep, still dispatch the `goal-drive` leg, report `gated`.\n"+
				"     - **exit 1 (`NOT-FROZEN`)** — run the block as written.\n\n"+
				"   - **Tracked set** — write the set with `--write-tracked`.\n\n"+
				"   - **Sweep** — dispatch `supervisor:goal-sweep-reader` for the goal.\n")
		_, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("`dispatch anyway` branch"))
	})

	ginkgo.It("fails when the gate names no subject, so it would switch the whole round", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"   - **Gate — ask the frozen-tree predicate for THIS goal, before anything is read.**\n"+
				"     `claude-wrapper manager-predispatch --vault \"<vault-root>\" --predicate`\n\n"+
				"     - **exit 0 (`FROZEN`)** — skip the sweep, still dispatch the `goal-drive` leg, report `gated`.\n"+
				"     - **exit 1 (`NOT-FROZEN`)** — run the block as written.\n"+
				"     - **any other exit** — dispatch anyway and say so in the report.\n\n"+
				"   - **Tracked set** — write the set with `--write-tracked --subject \"<goal>\"`.\n\n"+
				"   - **Sweep** — dispatch `supervisor:goal-sweep-reader` for the goal.\n")
		_, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("gate clause names no `--subject`"))
	})

	ginkgo.It("fails when the report has no token for a gated goal", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			"   - **Gate — ask the frozen-tree predicate for THIS goal, before anything is read.**\n"+
				"     `claude-wrapper manager-predispatch --vault \"<vault-root>\" --subject \"<goal>\" --predicate`\n\n"+
				"     - **exit 0 (`FROZEN`)** — skip the block.\n"+
				"     - **exit 1 (`NOT-FROZEN`)** — run the block as written.\n"+
				"     - **any other exit** — dispatch anyway and say so in the report.\n\n"+
				"   - **Tracked set** — write the set with `--write-tracked`.\n\n"+
				"   - **Sweep** — dispatch `supervisor:goal-sweep-reader` for the goal.\n")
		_, stderr, code := runCheck(runTopicActPredicateGate, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no longer carries `gated`"))
	})
})
