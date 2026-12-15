// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakePsReader is the test seam: a synthetic process table, so a spec's verdict
// does not depend on which sessions happen to be running on the host.
type fakePsReader struct {
	table PsTable
	err   error
}

func (f fakePsReader) Table(_ context.Context) (PsTable, error) { return f.table, f.err }

var _ = ginkgo.Describe("the liveness oracle's gathering sources", func() {
	ctx := context.Background()

	ginkgo.Describe("OracleRows", func() {
		ginkgo.It("carries the store's live flag onto every row", func() {
			rows := OracleRows([]HeartbeatRow{
				{SessionID: "a", Live: true, Source: "mcp-timer"},
				{SessionID: "b", Live: false, Source: "mcp-timer"},
			})
			gomega.Expect(rows).To(gomega.HaveLen(2))
			gomega.Expect(rows[0].Live).ToNot(gomega.BeNil())
			gomega.Expect(*rows[0].Live).To(gomega.BeTrue())
			gomega.Expect(rows[1].Live).ToNot(gomega.BeNil())
			gomega.Expect(*rows[1].Live).To(gomega.BeFalse())
			gomega.Expect(rows[0].Source).To(gomega.Equal("mcp-timer"))
		})
	})

	ginkgo.Describe("parsePsTable", func() {
		ginkgo.It("splits pid from command and drops a command-less line", func() {
			table := parsePsTable("  123 claude --resume abc\n 456 \n789 node x\n")
			gomega.Expect(table).To(gomega.HaveLen(2))
			gomega.Expect(table[0][0]).To(gomega.Equal("123"))
			gomega.Expect(table[0][1]).To(gomega.Equal("claude --resume abc"))
			gomega.Expect(table[1][0]).To(gomega.Equal("789"))
		})
	})

	ginkgo.Describe("resumeTargets", func() {
		ginkgo.It("reads both --resume and --session-id, space and equals forms", func() {
			gomega.Expect(resumeTargets("claude --resume aaa")).To(gomega.Equal([]string{"aaa"}))
			gomega.Expect(resumeTargets("claude --resume=bbb")).To(gomega.Equal([]string{"bbb"}))
			gomega.Expect(resumeTargets("claude --session-id ccc")).To(gomega.Equal([]string{"ccc"}))
			gomega.Expect(resumeTargets("claude --session-id=ddd")).To(gomega.Equal([]string{"ddd"}))
		})

		ginkgo.It("does not guess from --continue, which names no id", func() {
			gomega.Expect(resumeTargets("claude --continue")).To(gomega.BeEmpty())
		})

		ginkgo.It("does not read a flag whose value is missing", func() {
			gomega.Expect(resumeTargets("claude --resume")).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("Holder", func() {
		ginkgo.It("reports held when one live process names the id", func() {
			table := PsTable{{"1", "claude --resume aaaa1111"}}
			state, detail := HolderFromTable(table, "aaaa1111")
			gomega.Expect(state).To(gomega.Equal(OracleHolderHeld))
			gomega.Expect(detail).To(gomega.ContainSubstring("1"))
		})

		ginkgo.It("matches a prefix, because the caller accepts one", func() {
			table := PsTable{{"1", "claude --session-id aaaa1111-2222"}}
			state, _ := HolderFromTable(table, "aaaa1111")
			gomega.Expect(state).To(gomega.Equal(OracleHolderHeld))
		})

		ginkgo.It("reports ambiguous when a prefix names two holders", func() {
			table := PsTable{{"1", "claude --resume aaaa1111-2222"}, {"2", "claude --resume aaaa1111-3333"}}
			state, _ := HolderFromTable(table, "aaaa1111")
			gomega.Expect(state).To(gomega.Equal(OracleHolderAmbiguous))
		})

		ginkgo.It("reports none when the table was read and nothing holds it", func() {
			state, _ := HolderFromTable(PsTable{{"1", "node x"}}, "aaaa1111")
			gomega.Expect(state).To(gomega.Equal(OracleHolderNone))
		})

		ginkgo.It("reports unreadable when the table could not be read", func() {
			state, _ := HolderFromTable(nil, "aaaa1111")
			gomega.Expect(state).To(gomega.Equal(OracleHolderUnreadable))
		})

		ginkgo.It("reports unreadable for an empty id, never none", func() {
			state, _ := HolderFromTable(PsTable{{"1", "node x"}}, "  ")
			gomega.Expect(state).To(gomega.Equal(OracleHolderUnreadable))
		})
	})

	ginkgo.Describe("Cluster Reachable", func() {
		ginkgo.It("is true while the marker is inside its TTL", func() {
			dir := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(dir, clusterReachabilityFile)
			gomega.Expect(os.WriteFile(path, []byte("{}"), 0o600)).To(gomega.Succeed())
			source := NewClusterSource(dir, time.Minute, fixedNow(time.Now()))
			gomega.Expect(source.Reachable(ctx)).ToNot(gomega.BeNil())
			gomega.Expect(*source.Reachable(ctx)).To(gomega.BeTrue())
		})

		ginkgo.It("is false once the marker is older than the TTL", func() {
			dir := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(dir, clusterReachabilityFile)
			gomega.Expect(os.WriteFile(path, []byte("{}"), 0o600)).To(gomega.Succeed())
			source := NewClusterSource(dir, time.Minute, fixedNow(time.Now().Add(time.Hour)))
			gomega.Expect(*source.Reachable(ctx)).To(gomega.BeFalse())
		})

		ginkgo.It("is false when no mirror has ever run", func() {
			source := NewClusterSource(ginkgo.GinkgoT().TempDir(), time.Minute, fixedNow(time.Now()))
			gomega.Expect(*source.Reachable(ctx)).To(gomega.BeFalse())
		})
	})

	ginkgo.Describe("Transcript Idle", func() {
		writeTranscript := func(dir, project, name string, age time.Duration) {
			sub := filepath.Join(dir, project)
			gomega.Expect(os.MkdirAll(sub, 0o700)).To(gomega.Succeed())
			path := filepath.Join(sub, name)
			gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(gomega.Succeed())
			stamp := time.Now().Add(-age)
			gomega.Expect(os.Chtimes(path, stamp, stamp)).To(gomega.Succeed())
		}

		ginkgo.It("reports the age of the newest matching transcript", func() {
			dir := ginkgo.GinkgoT().TempDir()
			writeTranscript(dir, "p1", "aaaa1111-2222.jsonl", time.Hour)
			writeTranscript(dir, "p2", "aaaa1111-2222.jsonl", time.Minute)
			source := NewTranscriptSource(dir, fixedNow(time.Now()))
			idle := source.Snapshot(ctx).Idle("aaaa1111")
			gomega.Expect(idle).ToNot(gomega.BeNil())
			gomega.Expect(*idle).To(gomega.BeNumerically("<", 5*time.Minute))
		})

		ginkgo.It("returns nil when no transcript matches", func() {
			source := NewTranscriptSource(ginkgo.GinkgoT().TempDir(), fixedNow(time.Now()))
			gomega.Expect(source.Snapshot(ctx).Idle("aaaa1111")).To(gomega.BeNil())
		})

		ginkgo.It("refuses a glob metacharacter rather than widening the match", func() {
			dir := ginkgo.GinkgoT().TempDir()
			writeTranscript(dir, "p1", "aaaa1111-2222.jsonl", time.Minute)
			source := NewTranscriptSource(dir, fixedNow(time.Now()))
			gomega.Expect(source.Snapshot(ctx).Idle("*")).To(gomega.BeNil())
			gomega.Expect(source.Snapshot(ctx).Idle("..")).To(gomega.BeNil())
			gomega.Expect(source.Snapshot(ctx).Idle("")).To(gomega.BeNil())
		})

		ginkgo.It("reuses a resolved idle inside the cache window", func() {
			dir := ginkgo.GinkgoT().TempDir()
			writeTranscript(dir, "p1", "aaaa1111-2222.jsonl", time.Minute)
			clock := libtime.NewCurrentDateTime()
			clock.SetNow(libtime.DateTime(time.Now()))
			source := NewTranscriptSource(dir, clock)
			first := source.Snapshot(ctx).Idle("aaaa1111")
			gomega.Expect(first).ToNot(gomega.BeNil())

			// Removing the transcript would make an uncached read answer nil;
			// a cached one still answers the resolved duration.
			gomega.Expect(os.RemoveAll(filepath.Join(dir, "p1"))).To(gomega.Succeed())
			second := source.Snapshot(ctx).Idle("aaaa1111")
			gomega.Expect(second).ToNot(gomega.BeNil())
			gomega.Expect(*second).To(gomega.Equal(*first))
		})

		ginkgo.It("re-stats once the cache window has passed", func() {
			dir := ginkgo.GinkgoT().TempDir()
			writeTranscript(dir, "p1", "aaaa1111-2222.jsonl", time.Minute)
			base := time.Now()
			clock := libtime.NewCurrentDateTime()
			clock.SetNow(libtime.DateTime(base))
			source := NewTranscriptSource(dir, clock)
			gomega.Expect(source.Snapshot(ctx).Idle("aaaa1111")).ToNot(gomega.BeNil())

			gomega.Expect(os.RemoveAll(filepath.Join(dir, "p1"))).To(gomega.Succeed())
			clock.SetNow(libtime.DateTime(base.Add(transcriptIdleCacheTTL + time.Second)))
			gomega.Expect(source.Snapshot(ctx).Idle("aaaa1111")).To(gomega.BeNil())
		})

		ginkgo.It("never reuses an old idle, so a write inside the TTL is seen", func() {
			dir := ginkgo.GinkgoT().TempDir()
			writeTranscript(dir, "p1", "aaaa1111-2222.jsonl", 10*time.Minute)
			base := time.Now()
			clock := libtime.NewCurrentDateTime()
			clock.SetNow(libtime.DateTime(base))
			source := NewTranscriptSource(dir, clock)
			first := source.Snapshot(ctx).Idle("aaaa1111")
			gomega.Expect(first).ToNot(gomega.BeNil())
			gomega.Expect(*first).To(gomega.BeNumerically(">", TranscriptRecentThreshold))

			// A write inside the TTL must be seen: the old answer was never cached.
			gomega.Expect(os.Chtimes(filepath.Join(dir, "p1", "aaaa1111-2222.jsonl"), base, base)).To(gomega.Succeed())
			second := source.Snapshot(ctx).Idle("aaaa1111")
			gomega.Expect(second).ToNot(gomega.BeNil())
			gomega.Expect(*second).To(gomega.BeNumerically("<=", TranscriptRecentThreshold))
		})
	})
})
