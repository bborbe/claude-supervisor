// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const managerAllowlistFixtureDoc = "# The manager permission tiers\n\n" +
	"## The operator-only class\n\n" +
	"| Form | What it covers |\n" +
	"|---|---|\n" +
	"| `prod` | prod things |\n" +
	"| `secret` | secret things |\n\n" +
	"## The list\n\n" +
	"| Tool | Prefix | Confinement | Why every extension is safe |\n" +
	"|---|---|---|---|\n" +
	"| `Bash` | `ls` | any path | lists directory entries |\n" +
	"| `Bash` | `make test` | `exact`, `clean-runner-config` | runs the committed suite |\n"

const managerAllowlistFixtureJSON = `{
  "version": 1,
  "entries": [
    { "tool": "Bash", "prefix": "ls" },
    { "tool": "Bash", "prefix": "make test", "exact": true, "confine": "clean-runner-config" }
  ]
}
`

const managerAllowlistFormsFixtureJSON = `{
  "cases": [
    { "form": "prod" },
    { "form": "secret" },
    { "command": "ls" }
  ]
}
`

var _ = ginkgo.Describe("manager-allowlist", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, managerAllowlistDocRel, managerAllowlistFixtureDoc)
		writeFixture(root, managerAllowlistJSONRel, managerAllowlistFixtureJSON)
		writeFixture(root, managerAllowlistFixtureRel, managerAllowlistFormsFixtureJSON)
	})

	run := func() (string, string, int) {
		return runCheck(runManagerAllowlist, root)
	}

	ginkgo.It("passes when the doc and the JSON agree and the forms match the fixture", func() {
		stdout, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"check-manager-allowlist: 2 entries agree between the doc and the JSON, " +
				"including tool, exact and confine; 2 operator-only forms agree between the " +
				"doc and the fixture.\n"))
	})

	ginkgo.It("fails naming an entry present in the JSON only", func() {
		writeFixture(root, managerAllowlistJSONRel, `{"entries":[
			{"tool":"Bash","prefix":"ls"},
			{"tool":"Bash","prefix":"make test","exact":true,"confine":"clean-runner-config"},
			{"tool":"Bash","prefix":"rm"}
		]}`)
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"but not documented: rm — the system would allow an entry the doc never describes."))
	})

	ginkgo.It("fails naming an entry present in the doc only", func() {
		writeFixture(root, managerAllowlistDocRel, managerAllowlistFixtureDoc+
			"| `Bash` | `rm` | any path | mutates |\n")
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			": rm — the doc promises an entry the system will not honour."))
	})

	ginkgo.It("fails naming the diverging entry when the confinement disagrees", func() {
		writeFixture(root, managerAllowlistDocRel, strings.Replace(
			managerAllowlistFixtureDoc,
			"| `Bash` | `ls` | any path |", "| `Bash` | `ls` | `exact` |", 1))
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			`"ls" — doc says Bash|exact=true|confine=none, JSON says Bash|exact=false|confine=none`))
	})

	ginkgo.It("fails naming the diverging entry when the tool disagrees", func() {
		writeFixture(root, managerAllowlistDocRel, strings.Replace(
			managerAllowlistFixtureDoc,
			"| `Bash` | `ls` |", "| `Read` | `ls` |", 1))
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(`"ls" — doc says Read|`))
	})

	ginkgo.It("fails a duplicate prefix in the doc", func() {
		writeFixture(root, managerAllowlistDocRel, managerAllowlistFixtureDoc+
			"| `Bash` | `ls` | any path | again |\n")
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			`lists "ls" twice — which entry matched would be undecidable.`))
	})

	ginkgo.It("fails a duplicate prefix in the JSON", func() {
		writeFixture(root, managerAllowlistJSONRel, `{"entries":[
			{"tool":"Bash","prefix":"ls"},
			{"tool":"Bash","prefix":"ls"},
			{"tool":"Bash","prefix":"make test","exact":true,"confine":"clean-runner-config"}
		]}`)
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			`lists "ls" twice — which entry matched would be undecidable.`))
	})

	ginkgo.It("fails a doc with no entry table header", func() {
		writeFixture(root, managerAllowlistDocRel, "# Permission\n\nNo table here.\n")
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			`has no entry table with a "Tool | Prefix" header`))
	})

	ginkgo.It("fails an entry table that parses to zero rows", func() {
		writeFixture(root, managerAllowlistDocRel, "# Permission\n\n"+
			"| Tool | Prefix | Confinement | Why |\n|---|---|---|---|\n\nnext\n")
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("parsed to zero rows"))
	})

	ginkgo.It("fails a documented operator-only form the fixture never exercises", func() {
		writeFixture(root, managerAllowlistFixtureRel, `{"cases":[{"form":"prod"}]}`)
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"documented operator-only forms no fixture case exercises: secret"))
	})

	ginkgo.It("fails a fixture form the doc never describes", func() {
		writeFixture(root, managerAllowlistFixtureRel,
			`{"cases":[{"form":"prod"},{"form":"secret"},{"form":"live-trade"}]}`)
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"fixture forms the doc never describes: live-trade"))
	})

	ginkgo.It("fails an operator-only Form cell that is not one backticked name", func() {
		writeFixture(root, managerAllowlistDocRel, strings.Replace(
			managerAllowlistFixtureDoc, "| `secret` | secret things |", "| secret | secret things |", 1))
		_, stderr, code := run()
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"operator-only row has a Form cell that is not one backticked name: secret"))
	})

	ginkgo.It("passes the repository's own allowlist and fixture", func() {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		stdout, stderr, code := runCheck(runManagerAllowlist, repoRoot)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^check-manager-allowlist: \d+ entries agree between the doc and the JSON, ` +
				`including tool, exact and confine; \d+ operator-only forms agree between the ` +
				`doc and the fixture\.\n$`))
	})
})
