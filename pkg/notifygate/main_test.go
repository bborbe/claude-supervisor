// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"bytes"
	"context"
	"io"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

var _ = ginkgo.Describe("main", func() {
	var deps notifygate.MainDeps
	var stdout, stderr *bytes.Buffer
	var locked, unlocked bool
	var ran bool

	beforeEach := func() {
		stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
		locked, unlocked, ran = false, false, false
		deps = notifygate.MainDeps{
			Stdout:     stdout,
			Stderr:     stderr,
			LedgerPath: func(layer string) string { return "/tmp/" + layer + ".json" },
			LoadLedger: func(context.Context, string) (map[string]notifygate.Entry, error) {
				return map[string]notifygate.Entry{}, nil
			},
			LockLedger: func(context.Context, string) (io.Closer, error) {
				locked = true
				return closerFunc(func() { unlocked = true }), nil
			},
			BuildInput: func(_ context.Context, gates []notifygate.Gate, ledger map[string]notifygate.Entry, layer string) (notifygate.RoundInput, error) {
				return notifygate.RoundInput{Gates: gates, Ledger: ledger, Me: "me", ItemsOK: true}, nil
			},
			RunRound: func(_ context.Context, in notifygate.RoundInput, out io.Writer) (map[string]notifygate.Entry, error) {
				ran = true
				gomega.Expect(locked).To(gomega.BeTrue(), "the lock must be held before the round runs")
				_, _ = io.WriteString(out, "ran\n")
				return in.Ledger, nil
			},
		}
	}

	ginkgo.BeforeEach(beforeEach)

	ginkgo.It("runs the round under the lock and exits 0", func() {
		deps.Stdin = strings.NewReader(`{"gates": []}`)
		gomega.Expect(notifygate.Main(context.Background(), []string{"--layer", "worker"}, deps)).To(gomega.Equal(0))
		gomega.Expect(ran).To(gomega.BeTrue())
		gomega.Expect(unlocked).To(gomega.BeTrue(), "the lock must be released")
	})

	ginkgo.It("exits 2 on a missing --layer, with argparse's text on stderr", func() {
		deps.Stdin = strings.NewReader(`{"gates": []}`)
		gomega.Expect(notifygate.Main(context.Background(), nil, deps)).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.HavePrefix(notifygate.UsageLine))
		gomega.Expect(ran).To(gomega.BeFalse())
	})

	ginkgo.It("exits 1 on a refused payload and does not run the round", func() {
		deps.Stdin = strings.NewReader(`{"other": []}`)
		gomega.Expect(notifygate.Main(context.Background(), []string{"--layer", "worker"}, deps)).To(gomega.Equal(1))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("stdin has no `gates` key"))
		gomega.Expect(ran).To(gomega.BeFalse())
		gomega.Expect(locked).To(gomega.BeFalse(), "a refused payload must not take the lock")
	})
})

type closerFunc func()

func (f closerFunc) Close() error { f(); return nil }
