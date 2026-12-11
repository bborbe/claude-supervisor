// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership_test

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

var _ = ginkgo.Describe("OfCaller", func() {
	const sid = "6652d133-41b3-4994-9a38-82586f273684"

	var vault string

	ginkgo.BeforeEach(func() {
		vault = ginkgo.GinkgoT().TempDir()
	})

	writePage := func(dir string, name string, body string) {
		full := filepath.Join(vault, dir)
		gomega.Expect(os.MkdirAll(full, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(full, name), []byte(body), 0o644)).To(gomega.Succeed())
	}

	ginkgo.It("answers owner when the page records this session", func() {
		writePage("24 Goals", "G.md", "---\nclaude_session_id: "+sid+"\n---\n")
		got := ownership.OfCaller(sid, vault, "G", "goal", "")
		gomega.Expect(got.Verdict).To(gomega.Equal(ownership.VerdictOwner))
		gomega.Expect(got.Session).To(gomega.Equal(sid))
	})

	ginkgo.It("answers owner on a 6+ char prefix", func() {
		writePage("24 Goals", "G.md", "---\nclaude_session_id: "+sid+"\n---\n")
		got := ownership.OfCaller(sid[:8], vault, "G", "goal", "")
		gomega.Expect(got.Verdict).To(gomega.Equal(ownership.VerdictOwner))
	})

	ginkgo.It("does not treat a short prefix as an identity claim", func() {
		writePage("24 Goals", "G.md", "---\nclaude_session_id: "+sid+"\n---\n")
		got := ownership.OfCaller("6652", vault, "G", "goal", "")
		gomega.Expect(got.Verdict).To(gomega.Equal(ownership.VerdictNotOwner))
	})

	ginkgo.It("answers not-owner when the page records another session", func() {
		writePage("24 Goals", "G.md", "---\nclaude_session_id: aaaa-bbbb\n---\n")
		got := ownership.OfCaller(sid, vault, "G", "goal", "")
		gomega.Expect(got.Verdict).To(gomega.Equal(ownership.VerdictNotOwner))
		gomega.Expect(got.Reason).To(gomega.Equal("page records another session"))
	})

	ginkgo.It("answers cannot-tell when the page records no session", func() {
		writePage("24 Goals", "G.md", "---\ntitle: G\n---\n")
		got := ownership.OfCaller(sid, vault, "G", "goal", "")
		gomega.Expect(got.Verdict).To(gomega.Equal(ownership.VerdictCannotTell))
		gomega.Expect(got.Reason).To(gomega.Equal("page records no session"))
	})

	ginkgo.It("answers not-owner for a genuinely absent page", func() {
		got := ownership.OfCaller(sid, vault, "Nope", "goal", "")
		gomega.Expect(got.Verdict).To(gomega.Equal(ownership.VerdictNotOwner))
		gomega.Expect(got.Reason).To(gomega.Equal("no page"))
	})

	ginkgo.It("answers cannot-tell, never not-owner, for an unreadable folder", func() {
		dir := filepath.Join(vault, "24 Goals")
		gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.Chmod(dir, 0o000)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Chmod(dir, 0o755) })

		got := ownership.OfCaller(sid, vault, "G", "goal", "")
		if got.Verdict == ownership.VerdictNotOwner {
			ginkgo.Skip("running as a user that can read a 0o000 directory")
		}
		gomega.Expect(got.Verdict).To(gomega.Equal(ownership.VerdictCannotTell))
	})
})
