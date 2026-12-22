// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"time"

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

	ginkgo.It("ends the stdin wait non-zero when the context is cancelled", func() {
		reader, writer := io.Pipe()
		defer func() { _ = writer.Close() }()
		deps.Stdin = reader
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan int, 1)
		go func() { done <- notifygate.Main(ctx, []string{"--layer", "worker"}, deps) }()

		gomega.Consistently(done, 100*time.Millisecond).ShouldNot(gomega.Receive())

		cancel()
		select {
		case code := <-done:
			gomega.Expect(code).To(gomega.Equal(1))
		case <-time.After(time.Second):
			ginkgo.Fail("Main did not return within 1s of the context cancel")
		}
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("interrupted while waiting on stdin"))
		gomega.Expect(ran).To(gomega.BeFalse())
	})

	ginkgo.It("keeps the commit when the context is cancelled between publish and commit, and a re-run does not re-notify", func() {
		payload := `{"gates": [{"owner": "owner-1", "text": "needs a decision", "session": "s1"}]}`
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		ledger := map[string]notifygate.Entry{}
		publishes, commits := 0, 0
		publishing := make(chan struct{})
		release := make(chan struct{})
		roundDeps := notifygate.MainDeps{
			Stdout:     &bytes.Buffer{},
			Stderr:     &bytes.Buffer{},
			LedgerPath: func(layer string) string { return "/tmp/" + layer + ".json" },
			LoadLedger: func(context.Context, string) (map[string]notifygate.Entry, error) {
				return ledger, nil
			},
			LockLedger: func(context.Context, string) (io.Closer, error) {
				return closerFunc(func() {}), nil
			},
			BuildInput: func(_ context.Context, gates []notifygate.Gate, loaded map[string]notifygate.Entry, layer string) (notifygate.RoundInput, error) {
				return notifygate.RoundInput{
					Gates:   gates,
					Ledger:  loaded,
					Me:      "me",
					ItemsOK: true,
					Notify:  notifygate.Notify{Env: "test", Type: "test", BaseURL: "http://localhost:1"},
					Now:     time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
					Publish: func(publishCtx context.Context, _ string) (string, error) {
						publishes++
						close(publishing)
						<-release
						if err := publishCtx.Err(); err != nil {
							return "", err
						}
						return "ok", nil
					},
					Commit: func(_ context.Context, entries map[string]notifygate.Entry, _ []string, updates map[string]notifygate.Entry, _ string) (map[string]notifygate.Entry, error) {
						commits++
						for key, update := range updates {
							entries[key] = update
						}
						return entries, nil
					},
				}, nil
			},
			RunRound: notifygate.RunRound,
		}

		roundDeps.Stdin = strings.NewReader(payload)
		done := make(chan int, 1)
		go func() { done <- notifygate.Main(ctx, []string{"--layer", "worker"}, roundDeps) }()
		<-publishing
		cancel() // the trap's effect: the context is cancelled between publish and commit
		close(release)
		select {
		case code := <-done:
			gomega.Expect(code).To(gomega.Equal(0))
		case <-time.After(time.Second):
			ginkgo.Fail("Main did not finish within 1s of the publish being released")
		}
		gomega.Expect(commits).To(gomega.Equal(1))
		gomega.Expect(ledger).To(gomega.HaveLen(1))
		gomega.Expect(publishes).To(gomega.Equal(1))

		roundDeps.Stdin = strings.NewReader(payload)
		gomega.Expect(notifygate.Main(context.Background(), []string{"--layer", "worker"}, roundDeps)).To(gomega.Equal(0))
		gomega.Expect(publishes).To(gomega.Equal(1), "the committed ledger must suppress a second notify")
	})
})

type closerFunc func()

func (f closerFunc) Close() error { f(); return nil }
