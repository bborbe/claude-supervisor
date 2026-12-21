// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("events-log pane join cache", func() {
	writeLog := func(dir, name string, records ...map[string]interface{}) {
		body := ""
		for _, record := range records {
			encoded, err := json.Marshal(record)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			body += string(encoded) + "\n"
		}
		gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).
			To(gomega.Succeed())
	}

	sessionsOf := func(gated map[string]bool) []string {
		ids := make([]string, 0, len(gated))
		for id := range gated {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return ids
	}

	ginkgo.It("joins digit panes to the newest session like the full LogItems fold", func() {
		dir := ginkgo.GinkgoT().TempDir()
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "pane-cache.tsv")
		writeLog(dir, "aaa.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i1", "pane": "16", "session_id": "old", "ts": 10.0},
			map[string]interface{}{"type": "open", "item_id": "i2", "pane": "16", "session_id": "newer", "ts": 20.0},
		)
		writeLog(dir, "bbb.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i3", "pane": "17", "session_id": "other", "ts": 15.0},
		)
		feed := Feed{
			Panes:  []string{"16", "17", "99"},
			Owners: map[string]string{},
			State:  FeedStateRead,
		}

		expected, _, _ := GatedSessionsFromPanes(
			context.Background(), feed, dir, "http://127.0.0.1:1")
		actual, _, _ := GatedSessionsFromPanesWithCache(
			context.Background(), feed, dir, "http://127.0.0.1:1", cachePath)

		gomega.Expect(sessionsOf(actual)).To(gomega.Equal(sessionsOf(expected)))
		gomega.Expect(sessionsOf(actual)).To(gomega.Equal([]string{"newer", "other"}))
	})

	ginkgo.It("serves an unchanged log from the cache without rereading it", func() {
		dir := ginkgo.GinkgoT().TempDir()
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "pane-cache.tsv")
		logPath := filepath.Join(dir, "aaa.events.jsonl")
		writeLog(dir, "aaa.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i1", "pane": "16", "session_id": "first", "ts": 10.0},
		)
		info, err := os.Stat(logPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		feed := Feed{Panes: []string{"16"}, Owners: map[string]string{}, State: FeedStateRead}

		first, _, _ := GatedSessionsFromPanesWithCache(
			context.Background(), feed, dir, "http://127.0.0.1:1", cachePath)
		gomega.Expect(sessionsOf(first)).To(gomega.Equal([]string{"first"}))

		// Rewrite the log with a same-length session id and restore the mtime: the
		// (size, mtime) fingerprint is unchanged, so the cache serves the old fold.
		writeLog(dir, "aaa.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i1", "pane": "16", "session_id": "other", "ts": 10.0},
		)
		gomega.Expect(os.Chtimes(logPath, info.ModTime(), info.ModTime())).To(gomega.Succeed())

		second, _, _ := GatedSessionsFromPanesWithCache(
			context.Background(), feed, dir, "http://127.0.0.1:1", cachePath)
		gomega.Expect(sessionsOf(second)).To(gomega.Equal([]string{"first"}))
	})

	ginkgo.It("re-reads a log whose size or mtime changed", func() {
		dir := ginkgo.GinkgoT().TempDir()
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "pane-cache.tsv")
		logPath := filepath.Join(dir, "aaa.events.jsonl")
		writeLog(dir, "aaa.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i1", "pane": "16", "session_id": "first", "ts": 10.0},
		)
		feed := Feed{Panes: []string{"16"}, Owners: map[string]string{}, State: FeedStateRead}
		gomega.Expect(sessionsOf(func() map[string]bool {
			out, _, _ := GatedSessionsFromPanesWithCache(
				context.Background(), feed, dir, "http://127.0.0.1:1", cachePath)
			return out
		}())).To(gomega.Equal([]string{"first"}))

		writeLog(dir, "aaa.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i2", "pane": "16", "session_id": "second", "ts": 30.0},
		)
		info, err := os.Stat(logPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		moved := info.ModTime().Add(2 * time.Second)
		gomega.Expect(os.Chtimes(logPath, moved, moved)).To(gomega.Succeed())

		updated, _, _ := GatedSessionsFromPanesWithCache(
			context.Background(), feed, dir, "http://127.0.0.1:1", cachePath)
		gomega.Expect(sessionsOf(updated)).To(gomega.Equal([]string{"second"}))
	})

	ginkgo.It("rebuilds from the logs when the cache file is corrupt", func() {
		dir := ginkgo.GinkgoT().TempDir()
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "pane-cache.tsv")
		writeLog(dir, "aaa.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i1", "pane": "16", "session_id": "first", "ts": 10.0},
		)
		gomega.Expect(os.WriteFile(cachePath, []byte("garbage\n"), 0o600)).To(gomega.Succeed())
		feed := Feed{Panes: []string{"16"}, Owners: map[string]string{}, State: FeedStateRead}

		out, _, _ := GatedSessionsFromPanesWithCache(
			context.Background(), feed, dir, "http://127.0.0.1:1", cachePath)

		gomega.Expect(sessionsOf(out)).To(gomega.Equal([]string{"first"}))
	})

	ginkgo.It("drops a removed log from the join", func() {
		dir := ginkgo.GinkgoT().TempDir()
		cachePath := filepath.Join(ginkgo.GinkgoT().TempDir(), "pane-cache.tsv")
		writeLog(dir, "aaa.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i1", "pane": "16", "session_id": "first", "ts": 10.0},
		)
		writeLog(dir, "bbb.events.jsonl",
			map[string]interface{}{"type": "open", "item_id": "i2", "pane": "17", "session_id": "second", "ts": 10.0},
		)
		feed := Feed{Panes: []string{"16", "17"}, Owners: map[string]string{}, State: FeedStateRead}
		first, _, _ := GatedSessionsFromPanesWithCache(
			context.Background(), feed, dir, "http://127.0.0.1:1", cachePath)
		gomega.Expect(sessionsOf(first)).To(gomega.Equal([]string{"first", "second"}))

		gomega.Expect(os.Remove(filepath.Join(dir, "aaa.events.jsonl"))).To(gomega.Succeed())

		second, _, _ := GatedSessionsFromPanesWithCache(
			context.Background(), feed, dir, "http://127.0.0.1:1", cachePath)
		gomega.Expect(sessionsOf(second)).To(gomega.Equal([]string{"second"}))
	})
})
