// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeworker_test

import (
	"bytes"
	"context"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closeworker"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

var _ = ginkgo.Describe("running the close command", func() {
	var (
		out    *bytes.Buffer
		errOut *bytes.Buffer
	)

	ginkgo.BeforeEach(func() {
		out = &bytes.Buffer{}
		errOut = &bytes.Buffer{}
	})

	ginkgo.It("is a usage failure with no session id", func() {
		code := closeworker.Run(context.Background(), nil, out, errOut, managerfleet.CloseDeps{})
		gomega.Expect(code).To(gomega.Equal(closeworker.UsageExitCode))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("usage:"))
		gomega.Expect(out.String()).To(gomega.BeEmpty())
	})

	// The binary ships before its readers do, and it must fail CLOSED: a close
	// that ran with its task and liveness guards disabled would look guarded and
	// not be.
	ginkgo.It("refuses not-wired when the readers are absent", func() {
		code := closeworker.Run(context.Background(), []string{"--dry-run", "sid"}, out, errOut,
			managerfleet.CloseDeps{})

		gomega.Expect(code).To(gomega.Equal(1))
		// The token must be the FIRST stdout line — it is the caller's contract.
		gomega.Expect(strings.SplitN(out.String(), "\n", 2)[0]).
			To(gomega.Equal(managerfleet.TokenNotWired))
	})
})
