// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The replay window is the only place a session's line index is computed rather
// than counted, so an off-by-one here renumbers every replayed event. The handler
// asks for Last-Event-ID+1, so a shift of one silently drops an event — possibly a
// `result` — on the first reconnect after any restart, and the drift grows by one
// per restart. These specs pin the numbering against the file's own contents.
//
// Every line's payload is its own decimal index, so the spec can compare the
// sequence number the tailer assigned against the number written in the line
// itself — two independent sources that must agree.
var _ = ginkgo.Describe("replaying a large event file", func() {
	const lineDigits = 96

	// writeBigEventFile writes lines whose payload is the line's own index, padded
	// to a fixed width so no line length divides the window evenly and the
	// partial-line discard is exercised.
	writeBigEventFile := func() (path string, lines int) {
		dir := ginkgo.GinkgoT().TempDir()
		path = filepath.Join(dir, sessionEventsName)

		var builder strings.Builder
		for builder.Len() <= maxBackfillBytes+4096 {
			fmt.Fprintf(&builder, "%0*d\n", lineDigits, lines)
			lines++
		}
		gomega.Expect(os.WriteFile(path, []byte(builder.String()), 0o600)).To(gomega.Succeed())
		return path, lines
	}

	ginkgo.It("reports a skip count equal to the number of lines before the replay", func() {
		path, _ := writeBigEventFile()

		file, err := os.Open(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer func() { _ = file.Close() }()

		start, skipped := backfillWindow(file)
		gomega.Expect(start).To(gomega.BeNumerically(">", 0))
		gomega.Expect(start).To(gomega.BeNumerically("<", maxBackfillBytes+4096))
		// Independent of how the function arrived at the number: the lines before
		// `start` are exactly the lines whose index is below the skip count.
		gomega.Expect(countNewlines(file, start)).To(gomega.Equal(skipped))
	})

	ginkgo.It("numbers the first replayed line by its own index", func() {
		path, lines := writeBigEventFile()

		var (
			mu        sync.Mutex
			firstSeq  int
			firstLine string
			seen      bool
			emitted   int
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan struct{})
		go func() {
			defer close(done)
			tailFile(
				ctx,
				path,
				func(seq int, line []byte, _ bool) {
					mu.Lock()
					defer mu.Unlock()
					if !seen {
						firstSeq = seq
						firstLine = string(line)
						seen = true
					}
					emitted++
				},
				func() bool { return true },
				false,
			)
		}()
		<-done

		mu.Lock()
		defer mu.Unlock()

		gomega.Expect(seen).To(gomega.BeTrue(), "the tailer emitted nothing")

		index, err := strconv.Atoi(strings.TrimSpace(firstLine))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		// The line says which line it is; the tailer must agree. Under the
		// off-by-one this reads index-1.
		gomega.Expect(firstSeq).To(gomega.Equal(index))
		gomega.Expect(index).To(gomega.BeNumerically(">", 0))
		gomega.Expect(emitted).To(gomega.Equal(lines - index))
	})
})

// A fresh spawn's event file is created EMPTY by startChild, so nothing in it is
// history — however late the tailer goroutine is scheduled.
//
// This is the hang of 2026-12-13: `startChild` starts the tailer after cmd.Start
// and a store write, and tailFile took its replay boundary from the file's size
// when the tailer first ran. Under CI load the child answered before that Stat,
// the `result` was classified as a replay, applyResult returned early, and the
// turn's terminal verdict was never filed — leaving the spec waiting on
// `ledger.signal` for the full five-minute guard with only `[running]` written.
var _ = ginkgo.Describe("a fresh session's event file", func() {
	ginkgo.It("reports a line the child wrote before the tailer started as live", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, sessionEventsName)
		gomega.Expect(os.WriteFile(path, []byte(`{"type":"result"}`+"\n"), 0o600)).To(gomega.Succeed())

		var (
			mu       sync.Mutex
			replayed []bool
		)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan struct{})
		go func() {
			defer close(done)
			tailFile(
				ctx,
				path,
				func(_ int, _ []byte, wasReplay bool) {
					mu.Lock()
					defer mu.Unlock()
					replayed = append(replayed, wasReplay)
				},
				func() bool { return true },
				true,
			)
		}()
		<-done

		mu.Lock()
		defer mu.Unlock()
		gomega.Expect(replayed).To(gomega.Equal([]bool{false}),
			"a fresh spawn has no history to replay")
	})

	ginkgo.It("classifies a resumed session's existing lines as a replay", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, sessionEventsName)
		gomega.Expect(os.WriteFile(path, []byte(`{"type":"result"}`+"\n"), 0o600)).To(gomega.Succeed())

		var (
			mu       sync.Mutex
			replayed []bool
		)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan struct{})
		go func() {
			defer close(done)
			tailFile(
				ctx,
				path,
				func(_ int, _ []byte, wasReplay bool) {
					mu.Lock()
					defer mu.Unlock()
					replayed = append(replayed, wasReplay)
				},
				func() bool { return true },
				false,
			)
		}()
		<-done

		mu.Lock()
		defer mu.Unlock()
		gomega.Expect(replayed).To(gomega.Equal([]bool{true}),
			"a resumed session appends to an existing file: its history must replay as history, or its closed turns are re-filed")
	})
})
