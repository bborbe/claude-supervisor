// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow_test

import (
	"bytes"
	"encoding/json"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/progresswindow"
)

var _ = ginkgo.Describe("progress-window CLI", func() {
	ginkgo.It("runs the CLI with --json and reports UNKNOWN for an unknown session", func() {
		w := newWorld()
		var stdout, stderr bytes.Buffer
		exit := progresswindow.Run([]string{
			"--session", "missing", "--anchor", w.anchor, "--json",
			"--now", progresswindow.ISO(w.now), "--since", progresswindow.ISO(w.since),
			"--until", progresswindow.ISO(w.until),
		}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(progresswindow.UnknownExit))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("UNKNOWN:"))
		var decoded map[string]any
		gomega.Expect(json.Unmarshal(stdout.Bytes(), &decoded)).To(gomega.Succeed())
		gomega.Expect(decoded["verdict"]).To(gomega.Equal("UNKNOWN"))
	})

	ginkgo.It("refuses bad arguments", func() {
		var stdout, stderr bytes.Buffer
		exit := progresswindow.Run([]string{}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("the following arguments are required: --session, --anchor"))
		stdout.Reset()
		stderr.Reset()
		exit = progresswindow.Run([]string{"--session", "s"}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("--anchor"))
		stdout.Reset()
		stderr.Reset()
		exit = progresswindow.Run([]string{"--session", "s", "--anchor", "a", "--wat"}, &stdout, &stderr)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("unrecognized arguments: --wat"))
	})
})
