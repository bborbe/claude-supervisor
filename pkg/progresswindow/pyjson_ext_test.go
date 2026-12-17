// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("pyjson timestamp and git helpers", func() {
	ginkgo.It("parses json.Number timestamps", func() {
		decoded, ok := DecodeJSON(`{"timestamp": 1760000000123}`)
		gomega.Expect(ok).To(gomega.BeTrue())
		record, ok := decoded.(*JSONObject)
		gomega.Expect(ok).To(gomega.BeTrue())
		stamp, err := ParseTS(record.value("timestamp"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(stamp).NotTo(gomega.BeNil())
		gomega.Expect(stamp.UTC().Format(time.RFC3339Nano)).To(gomega.Equal(time.UnixMilli(1760000000123).UTC().Format(time.RFC3339Nano)))
		fractional, ok := DecodeJSON(`{"timestamp": 1760000000123.5}`)
		gomega.Expect(ok).To(gomega.BeTrue())
		fractionalObject, ok := fractional.(*JSONObject)
		gomega.Expect(ok).To(gomega.BeTrue())
		stamp, err = ParseTS(fractionalObject.value("timestamp"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(stamp).NotTo(gomega.BeNil())
		want := time.Unix(0, 1760000000123*int64(time.Millisecond)+500000).UTC()
		gomega.Expect(stamp.Equal(want)).To(gomega.BeTrue())
	})

	ginkgo.It("ignores an empty rel in CommitsBetween", func() {
		repo := ginkgo.GinkgoT().TempDir()
		runGit := func(args ...string) {
			ginkgo.GinkgoT().Helper()
			cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
			out, err := cmd.CombinedOutput()
			gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
		}
		runGit("init", "-q", "-b", "master")
		gomega.Expect(os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)).To(gomega.Succeed())
		runGit("add", "--", "a.txt")
		runGit("commit", "-q", "-m", "first")
		when := time.Now().UTC()
		empty := ""
		commits, err := CommitsBetween(repo, when.Add(-time.Hour), when.Add(time.Hour), &empty)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(commits).To(gomega.HaveLen(1))
	})
})
