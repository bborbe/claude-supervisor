// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/permission-tier.py`'s `_publish`.
var _ = ginkgo.Describe("PublishForm", func() {
	form := func(argv []string) string {
		got, err := PublishForm(argv)
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), argv)
		return got
	}

	ginkgo.It("refuses a message send and a package publish", func() {
		gomega.Expect(form([]string{"gog", "gmail", "messages", "send"})).To(gomega.Equal("publish"))
		gomega.Expect(form([]string{"npm", "publish"})).To(gomega.Equal("publish"))
		gomega.Expect(form([]string{"goreleaser", "release"})).To(gomega.Equal("publish"))
		gomega.Expect(form([]string{"docker", "push", "img"})).To(gomega.Equal("publish"))
	})

	ginkgo.It("reads a token dump as secret, not publish", func() {
		gomega.Expect(form([]string{"gog", "auth", "tokens", "show"})).To(gomega.Equal("secret"))
	})

	ginkgo.It("refuses a container prune as irreversible", func() {
		gomega.Expect(form([]string{"docker", "rm", "x"})).To(gomega.Equal("irreversible-delete"))
		gomega.Expect(form([]string{"docker", "volume", "rm", "v"})).
			To(gomega.Equal("irreversible-delete"))
	})

	ginkgo.It("refuses a write request by method or by body", func() {
		gomega.Expect(form([]string{"curl", "-X", "POST", "https://api.x/y"})).To(gomega.Equal("publish"))
		gomega.Expect(form([]string{"curl", "-d", "a=b", "https://x/y"})).To(gomega.Equal("publish"))
	})

	ginkgo.It("lets a localhost request through", func() {
		gomega.Expect(form([]string{"curl", "http://localhost:18080/x"})).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a curl whose method may come from an expansion", func() {
		_, err := PublishForm([]string{"curl", "$METHOD", "https://x"})
		gomega.Expect(stderrors.Is(err, ErrUnverifiable)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses a file transfer to a remote host", func() {
		gomega.Expect(form([]string{"ssh", "host"})).To(gomega.Equal("remote-host"))
	})

	ginkgo.It("leaves an ordinary command alone", func() {
		gomega.Expect(form([]string{"ls"})).To(gomega.BeEmpty())
	})
})
