// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package declaredwait

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/bulkdir"
)

// countingReader builds a Reader whose filesystem seams count calls, so a test
// can prove an unchanged log is not re-read.
type countingReader struct {
	reader *Reader
	reads  int
	stats  int
	scans  int
}

func newCountingReader() *countingReader {
	counter := &countingReader{reader: NewReader()}
	counter.reader.readFile = func(path string) ([]byte, error) {
		counter.reads++
		return os.ReadFile(path)
	}
	counter.reader.stat = func(path string) (os.FileInfo, error) {
		counter.stats++
		return os.Stat(path)
	}
	counter.reader.scanDir = func(ctx context.Context, dir string) ([]bulkdir.Entry, error) {
		counter.scans++
		return bulkdir.ScanDir(ctx, dir)
	}
	return counter
}

// cacheStopRecord builds one `Stop` event line.
func cacheStopRecord(ts float64, detail string) string {
	return fmt.Sprintf(`{"event":"Stop","ts":%.0f,"detail":%q}`, ts, detail)
}

func cacheWriteLog(dir, sid, body string) string {
	path := filepath.Join(dir, sid+".events.jsonl")
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
	return path
}

var _ = ginkgo.Describe("Reader cache", func() {
	var (
		dir string
		now time.Time
	)
	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		now = time.Date(2026, time.December, 19, 3, 0, 0, 0, time.UTC)
	})
	config := func() Config {
		return Config{StateDir: dir, MaxAge: time.Hour, Now: now}
	}

	ginkgo.It("does not re-read an unchanged log", func() {
		cacheWriteLog(dir, "aaaa1111", cacheStopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits")+"\n")
		counter := newCountingReader()

		first := counter.reader.DeclaredWaitIDs(config())
		second := counter.reader.DeclaredWaitIDs(config())

		gomega.Expect(first).To(gomega.Equal([]string{"aaaa1111"}))
		gomega.Expect(second).To(gomega.Equal(first))
		gomega.Expect(counter.reads).To(gomega.Equal(1), "the unchanged log must not be re-read")
		gomega.Expect(counter.scans).To(gomega.Equal(2), "each call lists the directory once")
		gomega.Expect(counter.stats).To(gomega.Equal(0), "the listing carries size and mtime, no per-log stat")
	})

	ginkgo.It("re-reads a log that grew and retires a wait its new Stop ends", func() {
		path := cacheWriteLog(dir, "bbbb2222", cacheStopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits")+"\n")
		counter := newCountingReader()
		gomega.Expect(counter.reader.DeclaredWaitIDs(config())).To(gomega.Equal([]string{"bbbb2222"}))

		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = file.WriteString(cacheStopRecord(float64(now.Unix())-10, "⚪ DONE") + "\n")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(file.Close()).To(gomega.Succeed())

		gomega.Expect(counter.reader.DeclaredWaitIDs(config())).To(gomega.BeEmpty())
		gomega.Expect(counter.reads).To(gomega.Equal(2))
	})

	ginkgo.It("re-reads a log rewritten to the same length when its mtime moved", func() {
		path := cacheWriteLog(dir, "cccc3333", cacheStopRecord(float64(now.Unix())-60, "⏰ Ends: pod A")+"\n")
		counter := newCountingReader()
		record, ok := counter.reader.WaitRecord(config(), "cccc3333")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Ends).To(gomega.Equal("pod A"))

		// Same byte length, different content, explicit later mtime.
		gomega.Expect(os.WriteFile(path,
			[]byte(cacheStopRecord(float64(now.Unix())-60, "⏰ Ends: pod B")+"\n"), 0o600)).
			To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, now, now.Add(time.Second))).To(gomega.Succeed())

		record, ok = counter.reader.WaitRecord(config(), "cccc3333")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Ends).To(gomega.Equal("pod B"))
		gomega.Expect(counter.reads).To(gomega.Equal(2))
	})

	ginkgo.It("recomputes the verdict from the caller's clock without re-reading", func() {
		cacheWriteLog(dir, "dddd4444", cacheStopRecord(float64(now.Unix())-30*60, "⏰ Ends: the build finishes")+"\n")
		counter := newCountingReader()

		fresh := config()
		record, ok := counter.reader.WaitRecord(fresh, "dddd4444")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(VerdictDeclared))

		later := config()
		later.Now = now.Add(2 * time.Hour)
		record, ok = counter.reader.WaitRecord(later, "dddd4444")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Verdict).To(gomega.Equal(VerdictExpired))
		gomega.Expect(counter.reads).To(gomega.Equal(1),
			"expiry is clock-driven and must not force a re-read")
	})

	ginkgo.It("drops a log that disappeared from the directory", func() {
		path := cacheWriteLog(dir, "eeee5555", cacheStopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits")+"\n")
		counter := newCountingReader()
		gomega.Expect(counter.reader.DeclaredWaitIDs(config())).To(gomega.Equal([]string{"eeee5555"}))
		gomega.Expect(os.Remove(path)).To(gomega.Succeed())

		gomega.Expect(counter.reader.DeclaredWaitIDs(config())).To(gomega.BeEmpty())
		counter.reader.mu.Lock()
		_, cached := counter.reader.files[path]
		counter.reader.mu.Unlock()
		gomega.Expect(cached).To(gomega.BeFalse())
	})

	ginkgo.It("tolerates null, non-dict and torn lines exactly as the map decode did", func() {
		body := cacheStopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits") + "\n" +
			"null\n" +
			"\"bare string\"\n" +
			"[1,2]\n" +
			"{\"event\":\"Stop\",\"ts\":\n"
		cacheWriteLog(dir, "ffff6666", body)

		record, ok := NewReader().WaitRecord(config(), "ffff6666")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Ends).To(gomega.Equal("the pod exits"))
	})

	ginkgo.It("evicts a pruned log even when StateDir carries a non-canonical override", func() {
		path := cacheWriteLog(dir, "gggg7777", cacheStopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits")+"\n")
		counter := newCountingReader()
		slash := config()
		slash.StateDir = dir + string(os.PathSeparator)
		gomega.Expect(counter.reader.DeclaredWaitIDs(slash)).To(gomega.Equal([]string{"gggg7777"}))
		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		gomega.Expect(counter.reader.DeclaredWaitIDs(slash)).To(gomega.BeEmpty())
		counter.reader.mu.Lock()
		_, cached := counter.reader.files[path]
		counter.reader.mu.Unlock()
		gomega.Expect(cached).To(gomega.BeFalse(),
			"a trailing-slash override must still evict the pruned entry")
	})

	ginkgo.It("works on a zero-value Reader and is safe for concurrent use", func() {
		cacheWriteLog(dir, "hhhh8888", cacheStopRecord(float64(now.Unix())-60, "⏰ Ends: the pod exits")+"\n")
		var zero Reader
		gomega.Expect(zero.DeclaredWaitIDs(config())).To(gomega.Equal([]string{"hhhh8888"}))
		record, ok := zero.WaitRecord(config(), "hhhh8888")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Ends).To(gomega.Equal("the pod exits"))

		reader := NewReader()
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					gomega.Expect(reader.DeclaredWaitIDs(config())).To(gomega.Equal([]string{"hhhh8888"}))
					_, ok := reader.WaitRecord(config(), "hhhh8888")
					gomega.Expect(ok).To(gomega.BeTrue())
				}
			}()
		}
		wg.Wait()
	})

	ginkgo.It("tolerates a non-string detail and a null ts on a Stop record", func() {
		body := `{"event":"Stop","ts":1700000000,"detail":{"not":"a string"}}` + "\n" +
			`{"event":"Stop","ts":null,"detail":"⏰ Ends: the pod exits"}` + "\n"
		cacheWriteLog(dir, "iiii9999", body)

		record, ok := NewReader().WaitRecord(config(), "iiii9999")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(record.Ends).To(gomega.Equal("the pod exits"))
		gomega.Expect(record.TS).To(gomega.BeNil())
	})
})

var _ = ginkgo.It("ReadWait tells an unreadable log from no wait", func() {
	cfg := Config{StateDir: ginkgo.GinkgoT().TempDir()}
	_, found, err := ReadWait(cfg, "none")
	gomega.Expect(found).To(gomega.BeFalse())
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	// A directory in the log's place exists and cannot be read as a file.
	gomega.Expect(os.Mkdir(filepath.Join(cfg.StateDir, "sid.events.jsonl"), 0o700)).To(gomega.Succeed())
	_, _, err = ReadWait(cfg, "sid")
	gomega.Expect(err).To(gomega.HaveOccurred())
})
