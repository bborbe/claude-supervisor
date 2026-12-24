// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionholds

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("registry read cache", func() {
	var (
		ctx context.Context
		dir string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
	})

	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
		return path
	}

	ginkgo.It("sees an added, changed and removed registry file", func() {
		write("a.json", `{"sessionId":"s1","name":"one"}`)
		names, err := registryNames(ctx, dir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(names).To(gomega.Equal(map[string]string{"one": "s1"}))

		write("b.json", `{"sessionId":"s2","name":"two"}`)
		names, err = registryNames(ctx, dir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(names).To(gomega.Equal(map[string]string{"one": "s1", "two": "s2"}))

		// Same path, new content and a distinct mtime stamp.
		changed := write("a.json", `{"sessionId":"s3","name":"renamed"}`)
		future := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(changed, future, future)).To(gomega.Succeed())
		names, err = registryNames(ctx, dir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(names).To(gomega.Equal(map[string]string{"renamed": "s3", "two": "s2"}))

		gomega.Expect(os.Remove(changed)).To(gomega.Succeed())
		names, err = registryNames(ctx, dir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(names).To(gomega.Equal(map[string]string{"two": "s2"}))
	})

	ginkgo.It("skips invalid JSON and sees it once it becomes valid", func() {
		bad := write("bad.json", `not json`)
		names, err := registryNames(ctx, dir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(names).To(gomega.BeEmpty())

		gomega.Expect(os.WriteFile(bad, []byte(`{"sessionId":"s9","name":"nine"}`), 0o644)).To(gomega.Succeed())
		future := time.Now().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(bad, future, future)).To(gomega.Succeed())
		names, err = registryNames(ctx, dir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(names).To(gomega.Equal(map[string]string{"nine": "s9"}))
	})

	ginkgo.It("answers liveSessions from the same cache", func() {
		write("a.json", `{"session_id":"legacy-1","name":"one"}`)
		live, err := liveSessions(ctx, dir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(live).To(gomega.Equal(map[string]bool{"legacy-1": true}))
	})
})
