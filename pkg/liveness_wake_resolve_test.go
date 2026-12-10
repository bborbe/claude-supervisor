// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("manager resolution", func() {
	const (
		liveSid  = "11111111-2222-4333-8444-555555555555"
		deadSid  = "99999999-8888-4777-8666-555555555555"
		thirdSid = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	)

	// newResolver builds both registries and a clock.
	newResolver := func() (string, string) {
		return ginkgo.GinkgoT().TempDir(), ginkgo.GinkgoT().TempDir()
	}

	// writeRegistration places a `worker-manager/<sid>.json`.
	writeRegistration := func(dir, sid, subject, branch string, resolvedAt time.Time) {
		body := `{"subject":"` + subject + `","branch":"` + branch +
			`","resolved_at":"` + resolvedAt.UTC().Format(time.RFC3339Nano) + `"}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, sid+".json"),
			[]byte(body), 0o644)).To(gomega.Succeed())
	}

	// writeMarker places a `<branch>--<base>.session` with the given mtime.
	writeMarker := func(dir, branch, base, sid string, mtime time.Time) {
		path := filepath.Join(dir, branch+"--"+base+".session")
		gomega.Expect(os.WriteFile(path, []byte(sid+"\n"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
	}

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	ginkgo.It("prefers a LIVE marker registration over a newer DEAD one", func() {
		// ⚠️ The measured case: `worker-manager/` had no registration for the live
		// Development Pipeline Throughput manager, and its newest record named a session
		// dead for 135 h — so every wake read NO-PANE against a dead session while the
		// real manager went unwoken.
		managerDir, markerDir := newResolver()
		// ⚠️ The DEAD registration must be the NEWER one, or recency alone picks the live
		// session and the test proves nothing — the mutation that ignores liveness passed
		// against the first version of this fixture.
		writeRegistration(managerDir, deadSid, "Some Goal", "goal", now.Add(-time.Minute))
		writeMarker(markerDir, "goal", "some-goal", liveSid, now.Add(-time.Hour))

		sid, branch, live := ResolveManagerSession(managerDir, markerDir, "Some Goal", "auto",
			func() (map[string]bool, bool) { return map[string]bool{liveSid: true}, true })

		gomega.Expect(sid).To(gomega.Equal(liveSid))
		gomega.Expect(branch).To(gomega.Equal("goal"))
		gomega.Expect(live).NotTo(gomega.BeNil())
		gomega.Expect(*live).To(gomega.BeTrue())
	})

	ginkgo.It("takes the newest LIVE registration when several are live", func() {
		managerDir, markerDir := newResolver()
		writeRegistration(managerDir, liveSid, "Some Goal", "goal", now.Add(-time.Hour))
		writeRegistration(managerDir, thirdSid, "Some Goal", "goal", now.Add(-time.Minute))

		sid, _, live := ResolveManagerSession(managerDir, markerDir, "Some Goal", "auto",
			func() (map[string]bool, bool) {
				return map[string]bool{liveSid: true, thirdSid: true}, true
			})
		gomega.Expect(sid).To(gomega.Equal(thirdSid), "newest live wins")
		gomega.Expect(*live).To(gomega.BeTrue())
	})

	ginkgo.It("reports the newest DEAD registration when none is live", func() {
		managerDir, markerDir := newResolver()
		writeRegistration(managerDir, deadSid, "Some Goal", "goal", now.Add(-time.Hour))
		writeRegistration(managerDir, thirdSid, "Some Goal", "goal", now.Add(-time.Minute))

		sid, _, live := ResolveManagerSession(managerDir, markerDir, "Some Goal", "auto",
			func() (map[string]bool, bool) { return map[string]bool{}, true })
		gomega.Expect(sid).To(gomega.Equal(thirdSid))
		gomega.Expect(live).NotTo(gomega.BeNil())
		gomega.Expect(*live).To(gomega.BeFalse())
	})

	ginkgo.It("reports UNKNOWN when the registry cannot be read", func() {
		// Liveness unknown is not death: the wake proceeds on recency and the pane lookup
		// is the gate.
		managerDir, markerDir := newResolver()
		writeRegistration(managerDir, deadSid, "Some Goal", "goal", now.Add(-time.Hour))

		sid, _, live := ResolveManagerSession(managerDir, markerDir, "Some Goal", "auto",
			func() (map[string]bool, bool) { return nil, false })
		gomega.Expect(sid).To(gomega.Equal(deadSid))
		gomega.Expect(live).To(gomega.BeNil())
	})

	ginkgo.It("resolves nothing when no registration names the subject", func() {
		managerDir, markerDir := newResolver()
		writeRegistration(managerDir, deadSid, "Another Goal", "goal", now)

		sid, branch, live := ResolveManagerSession(managerDir, markerDir, "Some Goal", "auto",
			func() (map[string]bool, bool) { return map[string]bool{}, true })
		gomega.Expect(sid).To(gomega.BeEmpty())
		gomega.Expect(branch).To(gomega.BeEmpty())
		gomega.Expect(live).To(gomega.BeNil())
	})

	ginkgo.It("honours an explicit tier and ignores the other branches", func() {
		managerDir, markerDir := newResolver()
		writeRegistration(managerDir, deadSid, "Some Goal", "topic", now.Add(-time.Minute))
		writeRegistration(managerDir, liveSid, "Some Goal", "goal", now.Add(-time.Hour))

		sid, branch, _ := ResolveManagerSession(managerDir, markerDir, "Some Goal", "goal",
			func() (map[string]bool, bool) { return map[string]bool{liveSid: true}, true })
		gomega.Expect(sid).To(gomega.Equal(liveSid))
		gomega.Expect(branch).To(gomega.Equal("goal"))
	})

	ginkgo.It("ignores a non-session record in the registration directory", func() {
		// `last-<vault>.json` and friends live in the same directory.
		managerDir, markerDir := newResolver()
		gomega.Expect(os.WriteFile(filepath.Join(managerDir, "last-private-personal.json"),
			[]byte(`{"subject":"Some Goal","branch":"goal"}`), 0o644)).To(gomega.Succeed())

		sid, _, _ := ResolveManagerSession(managerDir, markerDir, "Some Goal", "auto",
			func() (map[string]bool, bool) { return map[string]bool{}, true })
		gomega.Expect(sid).To(gomega.BeEmpty())
	})

	ginkgo.It("matches the subject case- and space-insensitively", func() {
		managerDir, markerDir := newResolver()
		writeRegistration(managerDir, deadSid, "  some GOAL ", "goal", now)

		sid, _, _ := ResolveManagerSession(managerDir, markerDir, "Some Goal", "auto",
			func() (map[string]bool, bool) { return map[string]bool{}, true })
		gomega.Expect(sid).To(gomega.Equal(deadSid))
	})
})
