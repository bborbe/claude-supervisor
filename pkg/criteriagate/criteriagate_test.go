// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package criteriagate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("criterion gate", func() {
	// The parity fixtures are the Python's own stdout, captured before the script
	// was deleted. A drift here is a behaviour change, not a formatting taste.
	ginkgo.DescribeTable("matches the Python on a captured fixture",
		func(name string) {
			dir := "testdata"
			payload, err := os.ReadFile(filepath.Join(dir, name+".json"))
			gomega.Expect(err).To(gomega.BeNil())
			want, err := os.ReadFile(filepath.Join(dir, name+".out"))
			gomega.Expect(err).To(gomega.BeNil())

			var stdout, stderr bytes.Buffer
			code := RunCLI(bytes.NewReader(payload), &stdout, &stderr, []string{"decide"})

			gomega.Expect(code).To(gomega.Equal(ExitOK), stderr.String())
			gomega.Expect(stdout.String()).To(gomega.Equal(string(want)))
		},
		ginkgo.Entry("open / ticked / supports / untraced / card", "basic"),
		ginkgo.Entry("covered by a live task", "covered"),
		ginkgo.Entry("criteria met aborts leftovers", "met"),
		ginkgo.Entry("a no-change tick builds no card", "skip"),
	)

	ginkgo.It("treats an in-progress box as unticked", func() {
		sc, _ := ParseCriteria("# Success Criteria\n\n- [/] SC1: half done\n")
		gomega.Expect(sc).To(gomega.HaveLen(1))
		gomega.Expect(sc[0].Ticked).To(gomega.BeFalse())
	})

	ginkgo.It("reads a CRLF page the same as an LF one", func() {
		lf := "# Success Criteria\r\n\r\n- [x] SC1: done\r\n"
		sc, _ := ParseCriteria(lf)
		gomega.Expect(sc).To(gomega.HaveLen(1))
		gomega.Expect(sc[0].Ticked).To(gomega.BeTrue())
	})

	ginkgo.DescribeTable("refuses a malformed payload with exit 2",
		func(payload string) {
			var stdout, stderr bytes.Buffer
			code := RunCLI(strings.NewReader(payload), &stdout, &stderr, []string{"decide"})
			gomega.Expect(code).To(gomega.Equal(ExitMalformed))
			gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		},
		ginkgo.Entry("not JSON", "not json"),
		ginkgo.Entry("not an object", "[]"),
		ginkgo.Entry("no goal", `{"goal_text": "", "rows": []}`),
		ginkgo.Entry("null goal_text", `{"goal": "g", "goal_text": null, "rows": []}`),
		ginkgo.Entry("null rows", `{"goal": "g", "goal_text": "", "rows": null}`),
		ginkgo.Entry("a row with no task", `{"goal": "g", "goal_text": "", "rows": [{"task": ""}]}`),
	)

	ginkgo.It("refuses an invocation that is not decide", func() {
		var stdout, stderr bytes.Buffer
		gomega.Expect(RunCLI(strings.NewReader("{}"), &stdout, &stderr, nil)).
			To(gomega.Equal(ExitMalformed))
	})

	ginkgo.It("escapes DEL the way Python's ensure_ascii does", func() {
		payload := `{"goal":"a` + "\x7f" + `b","goal_text":"# Success Criteria\n\n- [x] SC1: x\n","rows":[{"task":"T"}]}`
		var stdout, stderr bytes.Buffer
		code := RunCLI(strings.NewReader(payload), &stdout, &stderr, []string{"decide"})
		gomega.Expect(code).To(gomega.Equal(ExitOK), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`a\u007fb`))
		gomega.Expect(stdout.String()).NotTo(gomega.ContainSubstring("\x7f"))
	})

	ginkgo.It("accepts a whitespace-only task name, as the Python does", func() {
		payload := `{"goal":"g","goal_text":"","rows":[{"task":"  "}]}`
		var stdout, stderr bytes.Buffer
		code := RunCLI(strings.NewReader(payload), &stdout, &stderr, []string{"decide"})
		gomega.Expect(code).To(gomega.Equal(ExitOK), stderr.String())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"untraced"`))
	})

	ginkgo.It("sorts names before hashing the dedupe key", func() {
		gomega.Expect(DedupeKey("g", []string{"b", "a"})).
			To(gomega.Equal(DedupeKey("g", []string{"a", "b"})))
	})
})
