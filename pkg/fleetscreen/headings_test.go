// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetscreen_test

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetscreen"
)

// numberedRender is a round render in the `== N. Title ==` heading form the delegate
// produced on 2026-12-28 (invented ids and texts only).
const numberedRender = `Fleet round 1700000000.000000 — render

┌────────────┬─────────────┐
│ Fleet      │ 12 sessions │
└────────────┴─────────────┘

== 1. Roster ==
Fleet Manager marker: round 1700000000.000000 · workers: 1/2

== Readings ==
installed: 0.0.0 · live: 1

== 2. Next focus ==
Next focus: held — workers unknown

== 3. Classification (non-progressing rows) ==
CLASSIFICATION  12 classified · progressing=8 · parked=1
  A Parked Row [cccc3333] · idle · 14m ago · parked

== 4. Open with the operator ==
  aaaa1111 · asked-of-me · Operator: example ask for the fleet round

== 5. Needs-input (routed to manager row 11) ==
(none blocked)

== 6. Escalation report ==
(none)

== 7. Drive leg ==
Sent: 2

== 8. Read-only context sent this sweep ==
(none)

== 9. Course-correction drafts awaiting approval ==
(none)

== 10. Snapshot written ==
/var/state/fleet-snapshot.json · swept_at 2026-12-23T10:49:25Z

== 11. The round's debt ==
debt: none
`

// hashNumberedRender is the `## N. Title` heading form.
const hashNumberedRender = `Fleet round 1700000000.000000 — render

┌────────────┬─────────────┐
│ Fleet      │ 12 sessions │
└────────────┴─────────────┘

## 1. Roster
Fleet Manager marker: round 1700000000.000000

## 2. Next focus
Next focus: held — workers unknown

## 3. Classification (non-progressing rows)
CLASSIFICATION  12 classified · progressing=8

## 4. 📋 Open with the operator
  aaaa1111 · asked-of-me · Operator: example ask for the fleet round

## 5. Needs-input (routed to manager row 11)
(none blocked)

## 6. Escalation report
(none)

## 7. Drive leg
Sent: 2

## 8. Read-only context sent this sweep
(none)

## 9. Course-correction drafts awaiting approval
(none)

## 10. Snapshot written
/var/state/fleet-snapshot.json · swept_at 2026-12-23T10:49:25Z

## 11. The round's debt
debt: none

## Round readings (row 15)
installed: 0.0.0
`

// bareNumberedRender is the numbered-only heading form (no `#` or `==` markers).
const bareNumberedRender = `Fleet round 1700000000.000000 — render

┌────────────┬─────────────┐
│ Fleet      │ 12 sessions │
└────────────┴─────────────┘

1. Roster
Fleet Manager marker: round 1700000000.000000

2. Next focus
Next focus: held — workers unknown

3. Classification (non-progressing rows)
CLASSIFICATION  12 classified · progressing=8

4. 📋 Open with the operator
(none open)

5. Needs-input
(none blocked)

6. Escalation report
(none)

7. Drive leg
Sent: 2

8. Read-only context sent this sweep: none

9. Course-correction drafts awaiting approval: none

10. Snapshot written: DIGEST 2026-12-23T10:49:25Z

11. Round debt: none
`

// machineHalfRender is the `=== FLEET ROUND <round> — machine-half render ===` form the
// delegate produced on 2026-12-28 19:28 (invented ids and texts only): a decorated title
// line, a `## 1. Roster` heading with the roster metadata and box beneath it, then the ten
// numbered `## N. Title` headings.
const machineHalfRender = `=== FLEET ROUND 1700000000.000000 — machine-half render ===

## 1. Roster
marker: fleet round 1700000000.000000 · snapshot swept_at 2026-12-23T10:49:25Z · sessions 12
colours: backlog=10 (cyan 10) · default=18
workers: 1/2 (worker-sessions --count 1 · worker-target 2 config)

┌────────────┬─────────────┐
│ Fleet      │ 12 sessions │
└────────────┴─────────────┘

## 2. Next focus
Next focus: held — workers unknown

## 3. Classification (non-progressing rows)
CLASSIFICATION  12 classified · progressing=8

## 4. 📋 Open with the operator
(none open)

## 5. Needs-input (text only — for manager row 11)
(none blocked)

## 6. Escalation report (cause-first)
(none)

## 7. Drive leg
Sent: 2

## 8. Read-only context sent this sweep
(none)

## 9. Course-correction drafts awaiting approval
(none)

## 10. Snapshot written
/var/state/fleet-snapshot.json

## 11. The round's debt
debt: none

## Other round rows
other: 1
`

var _ = ginkgo.Describe("Headings", func() {
	ginkgo.It("normalizes every delegate heading form to the ten canonical headings", func() {
		for _, raw := range []string{numberedRender, hashNumberedRender, bareNumberedRender, machineHalfRender} {
			normalized := fleetscreen.NormalizeHeadings(raw)
			gomega.Expect(fleetscreen.MissingCanonicalHeadings(normalized)).To(gomega.BeEmpty(), normalized)
			gomega.Expect(fleetscreen.FirstLineIsMarker(normalized)).To(gomega.BeTrue())
			gomega.Expect(fleetscreen.RosterBeforeFirstHeading(normalized)).To(gomega.BeTrue())
			for _, line := range []string{"== 2.", "## 2. Next focus", "\n2. Next focus", "1. Roster", "## 1. Roster", "== 1. Roster =="} {
				gomega.Expect(normalized).NotTo(gomega.ContainSubstring(line), raw)
			}
		}
	})

	ginkgo.It("is idempotent on every heading form", func() {
		for _, raw := range []string{numberedRender, hashNumberedRender, bareNumberedRender, machineHalfRender} {
			once := fleetscreen.NormalizeHeadings(raw)
			gomega.Expect(fleetscreen.NormalizeHeadings(once)).To(gomega.Equal(once), raw)
		}
	})

	ginkgo.It("keeps inline content on the == and ## heading forms, a roster heading and a typographic apostrophe", func() {
		raw := `Fleet round 1700000000.000000 — render

┌────────────┬─────────────┐
│ Fleet      │ 12 sessions │
└────────────┴─────────────┘

== 1. Roster: 12 sessions ==
Fleet Manager marker: round 1700000000.000000

== 2. Next focus ==
Next focus: held — workers unknown

== 3. Classification (non-progressing rows) ==
CLASSIFICATION  12 classified

== 4. Open with the operator ==
(none open)

== 5. Needs-input ==
(none blocked)

== 6. Escalation report ==
(none)

== 7. Drive leg ==
Sent: 2

== 8. Read-only context sent this sweep: none ==

## 9. Course-correction drafts awaiting approval: none

== 10. Snapshot written: DIGEST 2026-12-23T10:49:25Z ==

== 11. The round’s debt: none ==
`
		normalized := fleetscreen.NormalizeHeadings(raw)
		gomega.Expect(fleetscreen.MissingCanonicalHeadings(normalized)).To(gomega.BeEmpty(), normalized)
		gomega.Expect(normalized).To(gomega.ContainSubstring("Roster: 12 sessions"))
		gomega.Expect(normalized).To(gomega.ContainSubstring("## Read-only context sent this sweep\nRead-only context sent this sweep: none\n"))
		gomega.Expect(normalized).To(gomega.ContainSubstring("## Course-correction drafts awaiting approval\nCourse-correction drafts awaiting approval: none\n"))
		gomega.Expect(normalized).To(gomega.ContainSubstring("## Snapshot written\nSnapshot written: DIGEST 2026-12-23T10:49:25Z\n"))
		gomega.Expect(normalized).To(gomega.ContainSubstring("## The round's debt\nThe round's debt: none\n"))
		gomega.Expect(normalized).NotTo(gomega.ContainSubstring("round’s debt"))
	})

	ginkgo.It("leaves content lines that merely start with a known key untouched", func() {
		raw := numberedRender + "\n1. Drive leg stuck\n## Drive leg summary\n"
		normalized := fleetscreen.NormalizeHeadings(raw)
		gomega.Expect(normalized).To(gomega.ContainSubstring("1. Drive leg stuck"))
		gomega.Expect(normalized).To(gomega.ContainSubstring("## Drive leg summary"))
	})

	ginkgo.It("keeps inline content written on a heading line", func() {
		normalized := fleetscreen.NormalizeHeadings(bareNumberedRender)
		gomega.Expect(normalized).To(gomega.ContainSubstring("## The round's debt\nRound debt: none\n"))
		gomega.Expect(normalized).To(gomega.ContainSubstring("## Snapshot written\nSnapshot written: DIGEST 2026-12-23T10:49:25Z\n"))
		gomega.Expect(normalized).To(gomega.ContainSubstring("## Read-only context sent this sweep\nRead-only context sent this sweep: none\n"))
	})

	ginkgo.It("leaves non-canonical sections alone", func() {
		normalized := fleetscreen.NormalizeHeadings(numberedRender)
		gomega.Expect(normalized).To(gomega.ContainSubstring("== Readings =="))
		hash := fleetscreen.NormalizeHeadings(hashNumberedRender)
		gomega.Expect(hash).To(gomega.ContainSubstring("## Round readings (row 15)"))
	})

	ginkgo.It("reports missing and duplicate canonical headings", func() {
		gomega.Expect(fleetscreen.MissingCanonicalHeadings(numberedRender)).To(gomega.HaveLen(10))
		normalized := fleetscreen.NormalizeHeadings(numberedRender)
		gomega.Expect(fleetscreen.MissingCanonicalHeadings(normalized)).To(gomega.BeEmpty())
		dup := normalized + "\n## Next focus\ndup\n"
		gomega.Expect(fleetscreen.MissingCanonicalHeadings(dup)).To(gomega.Equal([]string{"## Next focus"}))
	})

	ginkgo.It("rejects a roster table that comes after the first heading", func() {
		noRoster := strings.Replace(numberedRender, "┌────────────┬─────────────┐\n│ Fleet      │ 12 sessions │\n└────────────┴─────────────┘\n", "", 1)
		normalized := fleetscreen.NormalizeHeadings(noRoster)
		gomega.Expect(fleetscreen.RosterBeforeFirstHeading(normalized)).To(gomega.BeFalse())
		gomega.Expect(fleetscreen.FirstLineIsMarker(strings.Replace(numberedRender, "Fleet round 1700000000.000000 — render", "render output", 1))).To(gomega.BeFalse())
		gomega.Expect(fleetscreen.FirstLineIsMarker("=== FLEET ROUND 1700000000.000000 — machine-half render ===\n")).To(gomega.BeTrue())
	})

	ginkgo.It("parses the canonical headings for changed and section-4 rows", func() {
		screen := mustRender(fleetscreen.Input{
			Round:      "1700000000.000000",
			RenderPath: "/tmp/x/1700000000.000000.render",
			Render:     numberedRender,
			LedgerOK:   false,
		})
		gomega.Expect(screen).To(gomega.ContainSubstring(
			"changed: 12 classified · progressing=8 · parked=1 · 1 non-progressing row(s)"))
		gomega.Expect(screen).To(gomega.ContainSubstring("uncarded: aaaa1111 — aaaa1111 · asked-of-me · Operator: example ask for the fleet round"))
		gomega.Expect(screen).To(gomega.ContainSubstring("debt: none"))
	})

	ginkgo.It("rewrites the render on disk to the canonical headings when it writes the screen", func() {
		dir := ginkgo.GinkgoT().TempDir()
		renderPath := filepath.Join(dir, "r.render")
		gomega.Expect(os.WriteFile(renderPath, []byte(numberedRender), 0o600)).To(gomega.Succeed())
		var out, errOut strings.Builder
		code := fleetscreen.Run([]string{"--round", "r", "--dir", dir, "--board", "http://127.0.0.1:1"}, &out, &errOut, fixedNow)
		gomega.Expect(code).To(gomega.Equal(0), errOut.String())
		rewritten, err := os.ReadFile(renderPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fleetscreen.MissingCanonicalHeadings(string(rewritten))).To(gomega.BeEmpty())
		gomega.Expect(string(rewritten)).NotTo(gomega.ContainSubstring("== 2. Next focus =="))
		gomega.Expect(string(rewritten)).To(gomega.ContainSubstring("## Next focus"))
		gomega.Expect(fleetscreen.RosterBeforeFirstHeading(string(rewritten))).To(gomega.BeTrue())
	})
})
