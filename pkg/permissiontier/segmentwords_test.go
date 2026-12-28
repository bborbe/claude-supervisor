// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured by running `scripts/permission-tier.py`'s
// `segment_words`, before this port.
var _ = ginkgo.Describe("SegmentWords", func() {
	run := func(segment string) (map[string]string, []string, []string) {
		env, argv, writes, err := SegmentWords(segment)
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), segment)
		return env, argv, writes
	}

	ginkgo.It("leaves a plain command alone", func() {
		env, argv, writes := run("git push --force")
		gomega.Expect(env).To(gomega.BeEmpty())
		gomega.Expect(argv).To(gomega.Equal([]string{"git", "push", "--force"}))
		gomega.Expect(writes).To(gomega.BeEmpty())
	})

	ginkgo.It("lifts env assignments out of argv", func() {
		env, argv, _ := run("FOO=1 BAR=2 ls")
		gomega.Expect(env).To(gomega.Equal(map[string]string{"FOO": "1", "BAR": "2"}))
		gomega.Expect(argv).To(gomega.Equal([]string{"ls"}))
	})

	ginkgo.It("strips a passthrough and its operand", func() {
		for _, cmd := range []string{"timeout 30 git push", "nice -n 5 ls"} {
			_, argv, _ := run(cmd)
			gomega.Expect(argv[0]).NotTo(gomega.BeElementOf([]string{"timeout", "nice"}), cmd)
		}
	})

	ginkgo.It("lifts env's own assignments and keeps the command", func() {
		env, argv, _ := run("env FOO=1 git push")
		gomega.Expect(env).To(gomega.Equal(map[string]string{"FOO": "1"}))
		gomega.Expect(argv).To(gomega.Equal([]string{"git", "push"}))
	})

	ginkgo.It("records a redirect target as a write and keeps it out of argv", func() {
		_, argv, writes := run("echo k >~/.ssh/authorized_keys")
		gomega.Expect(argv).To(gomega.Equal([]string{"echo", "k"}))
		gomega.Expect(writes).To(gomega.Equal([]string{"~/.ssh/authorized_keys"}))
	})

	ginkgo.It("does not let a leading redirect become argv[0]", func() {
		_, argv, writes := run("> /dev/null git push --force")
		gomega.Expect(argv).To(gomega.Equal([]string{"git", "push", "--force"}))
		gomega.Expect(writes).To(gomega.Equal([]string{"/dev/null"}))
	})

	ginkgo.It("treats an input redirect as a redirect target but not a write", func() {
		_, argv, writes, redirects, err := SegmentWordsWithRedirects("cat < /tmp/in")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(argv).To(gomega.Equal([]string{"cat"}))
		gomega.Expect(writes).To(gomega.BeEmpty())
		gomega.Expect(redirects).To(gomega.Equal([]string{"/tmp/in"}))
	})

	ginkgo.It("drops a bare file-descriptor redirect", func() {
		_, argv, writes := run("echo 2>&1")
		gomega.Expect(argv).To(gomega.Equal([]string{"echo"}))
		gomega.Expect(writes).To(gomega.BeEmpty())
	})
})
