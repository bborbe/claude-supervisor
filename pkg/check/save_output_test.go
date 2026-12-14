// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const saveOutputValidWarning = "   ⚠️ **Never pipe this call through `tail`/`head` (no `| tail -1`) — print its full output and exit code in the round's transcript.** `SAVED digest differs` is the line a successful changed save prints and it is **not** the last line (the provenance lines follow it), so `| tail -1` drops it; the pipe also replaces the script's exit code with `tail`'s 0, so a failed save reads as a silent success. Run the command as written and keep `SAVE_EXIT=$?`: `SAVED digest differs` at exit **10** is a successful save, `SAVED no-change …` at exit **0** is a no-change tick, and any other exit (2/3) is a failed save to report.\n"

const saveOutputValidTopicSweep = "7. **Persist the record.**\n\n" +
	"   ```bash\n" +
	"   python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/manager-predispatch.py \\\n" +
	"     --vault \"<vault root>\" --subject \"<subject>\" --save \\\n" +
	"     --payload ~/.claude/state/manager-receipts/<slug>.sweep < /dev/null\n" +
	"   echo \"SAVE_EXIT=$?\"\n" +
	"   ```\n\n" +
	saveOutputValidWarning

const saveOutputValidGoalBlock = "       python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/manager-predispatch.py --vault \"<vault-root>\" --subject \"<subject>\" --save < /dev/null\n" +
	"       echo \"SAVE_EXIT=$?\"\n\n" +
	saveOutputValidWarning

const saveOutputValidGoalSweep = "  - **Persist the snapshot.**\n\n" + saveOutputValidGoalBlock

const saveOutputValidGoalStatus = "   ```bash\n" +
	"   python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/manager-predispatch.py --vault \"<vault-root>\" --subject \"<subject>\" --save < /dev/null\n" +
	"   echo \"SAVE_EXIT=$?\"\n" +
	"   ```\n\n" +
	saveOutputValidWarning

const saveOutputValidTopicAct = "   - **Save** — `manager-predispatch.py --vault \"<vault-root>\" --subject \"<goal>\" --save < /dev/null`,\n" +
	"     then `echo \"SAVE_EXIT=$?\"` — run both unpiped (exit **10** is success; never feed it a\n" +
	"     table on stdin). ⚠️ **Never pipe this call through `tail`/`head` (no `| tail -1`) — print its\n" +
	"     full output and exit code in the round's transcript.** `SAVED digest differs` is the line a\n" +
	"     successful changed save prints and it is **not** the last line (the provenance lines follow\n" +
	"     it), so `| tail -1` drops it; the pipe also replaces the script's exit code with `tail`'s 0,\n" +
	"     so a failed save reads as a silent success. Keep `SAVE_EXIT=$?`: `SAVED digest differs` at\n" +
	"     exit **10** is a successful save, `SAVED no-change …` at exit **0** is a no-change tick, and\n" +
	"     any other exit (2/3) is a failed save to report.\n"

var _ = ginkgo.Describe("save-output", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "commands/steps/topic-sweep.md", saveOutputValidTopicSweep)
		writeFixture(root, "commands/steps/goal-sweep.md", saveOutputValidGoalSweep)
		writeFixture(root, "commands/goal-status.md", saveOutputValidGoalStatus)
		writeFixture(root, "agents/topic-drive-act.md", saveOutputValidTopicAct)
	})

	ginkgo.It("passes when every save call site is unpiped and keeps its exit code", func() {
		stdout, stderr, code := runCheck(runSaveOutput, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"save-output ok: 4 save call sites run unpiped with `SAVE_EXIT=$?`, name " +
				"`SAVED digest differs` and forbid `tail -1`, and the 2 goal-tier clauses agree\n"))
	})

	ginkgo.It("fails when a save command is piped through tail -1", func() {
		writeFixture(root, "commands/steps/goal-sweep.md",
			strings.Replace(saveOutputValidGoalSweep,
				"--save < /dev/null",
				"--save < /dev/null 2>&1 | tail -1", 1))
		_, stderr, code := runCheck(runSaveOutput, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("pipes the save command"))
	})

	ginkgo.It("fails when the save command does not close stdin", func() {
		writeFixture(root, "commands/goal-status.md",
			strings.Replace(saveOutputValidGoalStatus,
				"--save < /dev/null",
				"--save", 1))
		_, stderr, code := runCheck(runSaveOutput, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not close stdin"))
	})

	ginkgo.It("fails when the exit code is not echoed", func() {
		writeFixture(root, "commands/steps/topic-sweep.md",
			strings.ReplaceAll(saveOutputValidTopicSweep, "echo \"SAVE_EXIT=$?\"\n", ""))
		_, stderr, code := runCheck(runSaveOutput, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("never echoes `SAVE_EXIT=$?`"))
	})

	ginkgo.It("fails when the warning no longer forbids tail -1", func() {
		writeFixture(root, "agents/topic-drive-act.md",
			strings.ReplaceAll(saveOutputValidTopicAct, "tail -1", "the last line"))
		_, stderr, code := runCheck(runSaveOutput, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not forbid the `tail -1`"))
	})

	ginkgo.It("fails when the two goal-tier clauses disagree", func() {
		writeFixture(root, "commands/goal-status.md",
			strings.Replace(saveOutputValidGoalStatus,
				saveOutputValidWarning,
				"   ⚠️ **Never pipe this call through `tail`/`head` (no `| tail -1`).** `SAVED digest differs` is not the last line; keep `SAVE_EXIT=$?`.\n",
				1))
		_, stderr, code := runCheck(runSaveOutput, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("disagree on the save output clause"))
	})

	ginkgo.It("fails when a call site is missing or carries no save command", func() {
		writeFixture(root, "commands/steps/topic-sweep.md", "no save here\n")
		_, stderr, code := runCheck(runSaveOutput, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries no `manager-predispatch.py ... --save`"))
	})
})
