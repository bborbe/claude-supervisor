// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// payloadWith renders the minimal exposition body a buffer test needs: one
// last-success gauge, so the buffer's own epoch is readable from the body.
func payloadWith(epoch int64) string {
	return fmt.Sprintf("# TYPE %s gauge\n%s %d\n", lastSuccessSeries, lastSuccessSeries, epoch)
}

// mutableGetter is a clock the test advances between ticks.
func mutableGetter(at time.Time) (libtime.CurrentDateTimeGetter, func(time.Time)) {
	current := at
	return libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(current)
		}), func(next time.Time) {
			current = next
		}
}

// failFromPusher fails every call from the Nth (1-indexed) onward, so a spec can
// let a replayed body land and then fail the tick's own body.
type failFromPusher struct {
	mu     sync.Mutex
	calls  int
	failAt int
	err    error
}

func (p *failFromPusher) Push(_ context.Context, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.calls >= p.failAt {
		return p.err
	}
	return nil
}

func (p *failFromPusher) setFailAt(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failAt = n
}

var _ = ginkgo.Describe("Buffer", func() {
	var (
		ctx context.Context
		dir string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = filepath.Join(ginkgo.GinkgoT().TempDir(), "session-census-buffer")
	})

	ginkgo.It("saves the body byte-for-byte with its hash and epoch", func() {
		buffer := &Buffer{Dir: dir}
		body := payloadWith(1000)

		entry, err := buffer.Save(ctx, body)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		stored, err := os.ReadFile(entry.Path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(stored)).To(gomega.Equal(body))
		gomega.Expect(entry.Stamp).To(gomega.Equal(int64(1000)))
		gomega.Expect(entry.Hash).To(gomega.Equal(hashOf(body)))
	})

	ginkgo.It("writes through a temp file so no partial entry is ever listed", func() {
		buffer := &Buffer{Dir: dir}
		entry, err := buffer.Save(ctx, payloadWith(1000))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		names, err := os.ReadDir(dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(names).To(gomega.HaveLen(1), "the temp file must be renamed away, never left beside the entry")
		gomega.Expect(names[0].Name()).To(gomega.Equal(filepath.Base(entry.Path)))
		gomega.Expect(strings.HasSuffix(names[0].Name(), ".tmp")).To(gomega.BeFalse())
	})

	ginkgo.It("lists entries oldest first and reports its length", func() {
		buffer := &Buffer{Dir: dir}
		for _, epoch := range []int64{3000, 1000, 2000} {
			_, err := buffer.Save(ctx, payloadWith(epoch))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}

		entries, err := buffer.Entries(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.HaveLen(3))
		gomega.Expect(entries[0].Stamp).To(gomega.Equal(int64(1000)))
		gomega.Expect(entries[2].Stamp).To(gomega.Equal(int64(3000)))
		gomega.Expect(buffer.Len(ctx)).To(gomega.Equal(3))
	})

	ginkgo.It("evicts the oldest entry beyond the limit", func() {
		buffer := &Buffer{Dir: dir, Limit: 2}
		for _, epoch := range []int64{1000, 2000, 3000} {
			_, err := buffer.Save(ctx, payloadWith(epoch))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		}

		entries, err := buffer.Entries(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.HaveLen(2))
		gomega.Expect(entries[0].Stamp).To(gomega.Equal(int64(2000)))
		gomega.Expect(entries[1].Stamp).To(gomega.Equal(int64(3000)))
	})

	ginkgo.It("treats a missing directory as empty rather than an error", func() {
		buffer := &Buffer{Dir: filepath.Join(dir, "absent")}
		entries, err := buffer.Entries(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(entries).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("FlushLine", func() {
	ginkgo.It("names the replay count, every hash and the newest capture epoch", func() {
		now := time.Date(2026, 12, 11, 17, 20, 0, 0, time.UTC)
		entries := []Entry{
			{Hash: "aaa", Stamp: 1765465500},
			{Hash: "bbb", Stamp: 1765465560},
		}

		line := FlushLine(now, entries)

		gomega.Expect(line).To(gomega.ContainSubstring("claude-session-census: FLUSH replayed=2"))
		gomega.Expect(line).To(gomega.ContainSubstring("sha256=aaa,bbb"))
		gomega.Expect(line).To(gomega.ContainSubstring("last_success=1765465560"))
	})
})

var _ = ginkgo.Describe("Tick buffering", func() {
	var (
		ctx     context.Context
		logPath string
		dir     string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		temp := ginkgo.GinkgoT().TempDir()
		logPath = filepath.Join(temp, "census.log")
		dir = filepath.Join(temp, "session-census-buffer")
	})

	ginkgo.It("buffers a failed push and replays it on the next landing tick", func() {
		start := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
		getter, advance := mutableGetter(start)
		pusher := &recordingPusher{err: fmt.Errorf("pushgateway unreachable")}
		buffer := &Buffer{Dir: dir}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot("s1", "s2"), nil
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			Buffer:      buffer,
			LogPath:     logPath,
			Now:         getter,
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())
		gomega.Expect(buffer.Len(ctx)).To(gomega.Equal(1))
		buffered, err := buffer.Entries(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		outageEpoch := buffered[0].Stamp
		outageHash := buffered[0].Hash

		pusher.mu.Lock()
		pusher.err = nil
		pusher.mu.Unlock()
		advance(start.Add(3 * time.Minute))
		gomega.Expect(tick.Tick(ctx)).To(gomega.Succeed())

		// The replay lands before the current body, so the newest write is last.
		gomega.Expect(pusher.count()).To(gomega.Equal(3))
		gomega.Expect(buffer.Len(ctx)).To(gomega.Equal(0))

		lines := readCensusLog(logPath)
		var flush string
		for _, line := range lines {
			if strings.Contains(line, "FLUSH") {
				flush = line
			}
		}
		gomega.Expect(flush).NotTo(gomega.BeEmpty())
		gomega.Expect(flush).To(gomega.ContainSubstring("replayed=1"))
		gomega.Expect(flush).To(gomega.ContainSubstring("sha256=" + outageHash))
		gomega.Expect(flush).To(gomega.ContainSubstring(fmt.Sprintf("last_success=%d", outageEpoch)))
	})

	ginkgo.It("keeps the entry queued when the replay push also fails", func() {
		getter, advance := mutableGetter(time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC))
		pusher := &recordingPusher{err: fmt.Errorf("pushgateway unreachable")}
		buffer := &Buffer{Dir: dir}
		// A different session set per tick, so the two rendered bodies differ and
		// the second save cannot overwrite the first.
		ids := []string{"s1"}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot(ids...), nil
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			Buffer:      buffer,
			LogPath:     logPath,
			Now:         getter,
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())
		ids = append(ids, "s2")
		advance(time.Date(2026, 12, 11, 16, 1, 0, 0, time.UTC))
		gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())

		gomega.Expect(buffer.Len(ctx)).To(gomega.Equal(2))
	})

	ginkgo.It("writes the FLUSH line even when this tick's own push then fails", func() {
		start := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
		getter, advance := mutableGetter(start)
		pusher := &failFromPusher{failAt: 1, err: fmt.Errorf("pushgateway unreachable")}
		buffer := &Buffer{Dir: dir}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot("s1", "s2"), nil
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			Buffer:      buffer,
			LogPath:     logPath,
			Now:         getter,
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())
		gomega.Expect(buffer.Len(ctx)).To(gomega.Equal(1))

		// The replayed body lands (call 2), the current body does not (call 3);
		// call 1 was the first tick's failed push.
		pusher.setFailAt(3)
		advance(start.Add(3 * time.Minute))
		gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())

		lines := readCensusLog(logPath)
		var flush, fail int
		for _, line := range lines {
			if strings.Contains(line, "FLUSH replayed=1") {
				flush++
			}
			if strings.Contains(line, "FAIL") {
				fail++
			}
		}
		gomega.Expect(flush).To(gomega.Equal(1), "a landed replay must stay recorded when the current push fails")
		gomega.Expect(fail).To(gomega.Equal(2), "one FAIL for each failed push, including the first tick's")
		// The replayed entry is gone; the body that just failed took its place.
		gomega.Expect(buffer.Len(ctx)).To(gomega.Equal(1))
	})

	ginkgo.It("replays before the snapshot, so an unreadable registry cannot hold a recovery back", func() {
		getter, advance := mutableGetter(time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC))
		pusher := &recordingPusher{}
		buffer := &Buffer{Dir: dir}
		_, err := buffer.Save(ctx, payloadWith(1797000000))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		readable := true
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				if readable {
					return censusSnapshot("s1", "s2"), nil
				}
				return Snapshot{Now: fixedCensusClock}, fmt.Errorf("registry unreadable")
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			Buffer:      buffer,
			LogPath:     logPath,
			Now:         getter,
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		readable = false
		advance(time.Date(2026, 12, 11, 16, 5, 0, 0, time.UTC))
		gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())

		gomega.Expect(pusher.count()).To(gomega.Equal(1), "the buffered body is pushed even though the snapshot failed")
		gomega.Expect(buffer.Len(ctx)).To(gomega.Equal(0))
		lines := readCensusLog(logPath)
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("FLUSH replayed=1"))
		gomega.Expect(lines[len(lines)-1]).To(gomega.ContainSubstring("FAIL registry unreadable"))
	})

	ginkgo.It("does not buffer when no buffer is wired", func() {
		pusher := &recordingPusher{err: fmt.Errorf("pushgateway unreachable")}
		tick := &Tick{
			Source: snapshotFunc(func(_ context.Context) (Snapshot, error) {
				return censusSnapshot("s1", "s2"), nil
			}),
			Tokens:      fastTokenReader(),
			Pusher:      pusher,
			LogPath:     logPath,
			Now:         fixedGetter(),
			Interval:    DefaultInterval,
			PushTimeout: time.Second,
		}

		gomega.Expect(tick.Tick(ctx)).NotTo(gomega.Succeed())
		gomega.Expect(pusher.count()).To(gomega.Equal(1))
		lines := readCensusLog(logPath)
		gomega.Expect(lines[len(lines)-1]).To(gomega.ContainSubstring("FAIL"))
	})
})
