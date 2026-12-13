// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// recordingRecordWriter records every record and the token it arrived with.
type recordingRecordWriter struct {
	mutex sync.Mutex
	posts []recordedPost
	seen  chan struct{}
}

// recordedPost is one post and its token.
type recordedPost struct {
	token  string
	record ObservedRecord
}

func (w *recordingRecordWriter) Post(_ context.Context, token string, record ObservedRecord) error {
	w.mutex.Lock()
	w.posts = append(w.posts, recordedPost{token: token, record: record})
	w.mutex.Unlock()
	select {
	case w.seen <- struct{}{}:
	default:
	}
	return nil
}

func (w *recordingRecordWriter) snapshot() []recordedPost {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	out := make([]recordedPost, len(w.posts))
	copy(out, w.posts)
	return out
}

var _ = ginkgo.Describe("TabRecordWriter", func() {
	ginkgo.It("adopts a live tab and posts its activity from the hook file", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "busy", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- tabWriter.Run(ctx) }()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())

		first := writer.snapshot()[0]
		gomega.Expect(first.token).To(gomega.Equal("tok-1"))
		gomega.Expect(first.record.SessionID).To(gomega.Equal("tab-1"))
		gomega.Expect(first.record.SessionType).To(gomega.Equal("tab"))
		gomega.Expect(first.record.Activity).To(gomega.Equal(ObservedActivityBusy))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})

	ginkgo.It("re-posts when the activity file changes", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "idle", Entrypoint: "cli",
		})
		heartbeatDir := ginkgo.GinkgoT().TempDir()
		attentionDir := ginkgo.GinkgoT().TempDir()
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"busy","at":"2026-12-13T09:41:11.123456Z"}`)

		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), nil, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			heartbeatDir, attentionDir,
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = tabWriter.Run(ctx) }()

		gomega.Eventually(func() []recordedPost {
			return writer.snapshot()
		}, time.Second, 5*time.Millisecond).ShouldNot(gomega.BeEmpty())

		// The turn ended: the Stop hook rewrites the file. A poll must turn that
		// into a second post rather than waiting for the 30 s re-post.
		writeTabFile(heartbeatDir, "tab-1.json",
			`{"session_id":"tab-1","state":"idle","at":"2026-12-13T09:41:12.000000Z"}`)
		gomega.Eventually(func() []ObservedRecord {
			posts := writer.snapshot()
			out := make([]ObservedRecord, 0, len(posts))
			for _, post := range posts {
				out = append(out, post.record)
			}
			return out
		}, time.Second, 5*time.Millisecond).Should(gomega.ContainElement(
			gomega.And(
				gomega.HaveField("Activity", ObservedActivityIdle),
				gomega.HaveField("SessionID", "tab-1"),
			),
		))

		cancel()
	})

	ginkgo.It("never adopts a headless child the wrapper holds", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "child-1", Status: "busy", Entrypoint: "cli",
		})
		writer := &recordingRecordWriter{seen: make(chan struct{}, 8)}
		tabWriter := NewTabRecordWriter(
			NewSessionRegistry(registryDir), fakeHeadless{"child-1": true}, writer,
			func(context.Context, string) (string, error) { return "tok-1", nil },
			ginkgo.GinkgoT().TempDir(), ginkgo.GinkgoT().TempDir(),
			WithTabRecordIntervals(5*time.Millisecond, 10*time.Millisecond, time.Hour),
		)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = tabWriter.Run(ctx) }()

		gomega.Consistently(func() []recordedPost {
			return writer.snapshot()
		}, 100*time.Millisecond, 10*time.Millisecond).Should(gomega.BeEmpty())
	})
})

// fakeHeadless answers Headless for a fixed set.
type fakeHeadless map[string]bool

func (f fakeHeadless) Headless(_ context.Context, sessionID string) bool { return f[sessionID] }

var _ = ginkgo.Describe("HeartbeatPoster with tab records", func() {
	ginkgo.It("stops stamping an interactive tab and keeps stamping a headless child", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntryNamed(dir, "tab", registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "idle", Entrypoint: "cli",
		})
		writeRegistryEntryNamed(dir, "child", registryFile{
			PID: os.Getpid(), SessionID: "child-1", Status: "idle", Entrypoint: "sdk-cli",
		})

		client := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		poster := NewHeartbeatPoster(
			NewSessionRegistry(dir), client, nil, time.Hour, WithTabRecords(),
		)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- poster.Run(ctx) }()

		gomega.Eventually(func() []HeartbeatRow {
			return client.snapshot()
		}, time.Second, 5*time.Millisecond).Should(gomega.HaveLen(1))

		rows := client.snapshot()
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("child-1"))

		cancel()
		gomega.Eventually(done, time.Second).Should(gomega.Receive(gomega.BeNil()))
	})
})
