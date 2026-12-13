// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"syscall"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("signalName and signalNumber", func() {
	// The pair exists so a restart's log line says "SIGTERM" rather than the
	// platform's prose ("terminated"), which reads like a status rather than a
	// signal. A drift here would make the line unattributable at exactly the
	// moment it is needed.
	ginkgo.DescribeTable("renders a signal the way `kill -l` reads it",
		func(sig syscall.Signal, name string, number int) {
			gomega.Expect(signalName(sig)).To(gomega.Equal(name))
			gomega.Expect(signalNumber(sig)).To(gomega.Equal(number))
		},
		ginkgo.Entry("SIGTERM", syscall.SIGTERM, "SIGTERM", 15),
		ginkgo.Entry("SIGINT", syscall.SIGINT, "SIGINT", 2),
	)

	ginkgo.It("reports -1 for a signal that is not a syscall.Signal", func() {
		// A plausible-looking zero would read as SIGHUP and quietly misattribute
		// the restart; -1 is an honest "not a syscall.Signal".
		gomega.Expect(signalNumber(fakeSignal{})).To(gomega.Equal(-1))
		gomega.Expect(signalName(fakeSignal{})).To(gomega.Equal("fake"))
	})
})

var _ = ginkgo.Describe("signalContext", func() {
	ginkgo.It("cancels the context on stop, without a signal", func() {
		// drainAndStop calls stop() first so a second signal arriving mid-drain
		// cannot re-enter; it must therefore cancel on its own.
		ctx, stop := signalContext()
		stop()

		gomega.Expect(ctx.Err()).To(gomega.Equal(context.Canceled))
	})

	ginkgo.It("tolerates stop being called twice", func() {
		// main defers stop() while drainAndStop calls it first, so every real
		// shutdown calls it at least twice.
		ctx, stop := signalContext()
		stop()
		gomega.Expect(func() { stop() }).NotTo(gomega.Panic())
		gomega.Expect(ctx.Err()).To(gomega.Equal(context.Canceled))
	})
})

var _ = ginkgo.Describe("cancelOnSignal", func() {
	ginkgo.It("cancels the context when a signal arrives", func() {
		ctx, cancel := context.WithCancel(context.Background())
		signals := make(chan os.Signal, 1)
		done := make(chan struct{})
		go func() {
			defer close(done)
			cancelOnSignal(cancel, signals, os.Getpid())
		}()

		signals <- syscall.SIGTERM

		gomega.Eventually(done).Should(gomega.BeClosed())
		gomega.Expect(ctx.Err()).To(gomega.Equal(context.Canceled))
	})

	ginkgo.It("does not cancel when the channel closes with no signal", func() {
		// A closed channel means Notify is gone, not that a signal arrived; a
		// cancel here would report a restart that never happened.
		ctx, cancel := context.WithCancel(context.Background())
		signals := make(chan os.Signal)
		close(signals)

		cancelOnSignal(cancel, signals, os.Getpid())

		gomega.Expect(ctx.Err()).To(gomega.BeNil())
	})
})

// fakeSignal is an os.Signal that is not a syscall.Signal.
type fakeSignal struct{}

func (fakeSignal) String() string { return "fake" }

func (fakeSignal) Signal() {}
