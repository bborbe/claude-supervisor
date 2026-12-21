// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the ledger tick body buffer", func() {
	ginkgo.It("reuses the retained buffer and resets it on take", func() {
		buf := takeLedgerTickBody()
		_, err := buf.WriteString("hello")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		putLedgerTickBody(buf)

		again := takeLedgerTickBody()
		gomega.Expect(again).To(gomega.BeIdenticalTo(buf))
		gomega.Expect(again.Len()).To(gomega.Equal(0))
		putLedgerTickBody(again)
	})

	ginkgo.It("does not retain a buffer larger than the keep bound", func() {
		big := &bytes.Buffer{}
		big.Grow(ledgerTickBodiesKeep + 1)
		putLedgerTickBody(big)

		next := takeLedgerTickBody()
		gomega.Expect(next).NotTo(gomega.BeIdenticalTo(big))
		putLedgerTickBody(next)
	})
})
