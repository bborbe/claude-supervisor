// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("inFlightCache", func() {
	now := time.Date(2026, 12, 23, 21, 0, 0, 0, time.UTC)

	ginkgo.It("reads each tool marker once per pass and still ages it by now", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "s1.tool.json")
		gomega.Expect(os.WriteFile(path,
			[]byte(fmt.Sprintf(`{"state":"open","ts":%d}`, now.Unix())), 0o600)).
			To(gomega.Succeed())
		cfg := Config{ToolMarkerDir: dir}
		cache := newInFlightCache()

		gomega.Expect(cache.marker(cfg, "s1").inFlight(now)).To(gomega.BeTrue())
		gomega.Expect(cache.marker(cfg, "s1").
			inFlight(now.Add(stuckMarkerSeconds * time.Second))).To(gomega.BeFalse())

		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		gomega.Expect(cache.marker(cfg, "s1").inFlight(now)).
			To(gomega.BeTrue(), "the same pass reuses the marker read")
		gomega.Expect(newInFlightCache().marker(cfg, "s1").inFlight(now)).
			To(gomega.BeFalse(), "a new pass reads the filesystem again")
	})

	ginkgo.It("stats each transcript once per pass and still ages it by now", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "s1.jsonl")
		gomega.Expect(os.WriteFile(path, []byte("{}\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, now, now)).To(gomega.Succeed())
		cfg := Config{TranscriptDir: dir}
		cache := newInFlightCache()

		gomega.Expect(cache.transcript(cfg, "s1").inFlight(now)).To(gomega.BeTrue())
		gomega.Expect(cache.transcript(cfg, "s1").
			inFlight(now.Add(liveWindow * time.Second))).To(gomega.BeFalse())

		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		gomega.Expect(cache.transcript(cfg, "s1").inFlight(now)).
			To(gomega.BeTrue(), "the same pass reuses the stat")
		gomega.Expect(newInFlightCache().transcript(cfg, "s1").inFlight(now)).
			To(gomega.BeFalse(), "a new pass stats again")
	})

	ginkgo.It("stats each heartbeat once per pass and still ages it by now", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "s1.json")
		gomega.Expect(os.WriteFile(path, []byte("{}"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, now, now)).To(gomega.Succeed())
		cfg := Config{HeartbeatDir: dir}
		cache := newInFlightCache()

		live, readable := cache.heartbeat(cfg, "s1").live(now)
		gomega.Expect(live).To(gomega.BeTrue())
		gomega.Expect(readable).To(gomega.BeTrue())
		live, _ = cache.heartbeat(cfg, "s1").live(now.Add(heartbeatTTLSeconds * time.Second))
		gomega.Expect(live).To(gomega.BeFalse())

		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		live, _ = cache.heartbeat(cfg, "s1").live(now)
		gomega.Expect(live).To(gomega.BeTrue(), "the same pass reuses the stat")
		live, readable = newInFlightCache().heartbeat(cfg, "s1").live(now)
		gomega.Expect(live).To(gomega.BeFalse())
		gomega.Expect(readable).To(gomega.BeTrue(), "a missing heartbeat file is readable")
	})

	ginkgo.It("serves SessionInFlight from the pass cache when one is set", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "s1.tool.json")
		gomega.Expect(os.WriteFile(path,
			[]byte(fmt.Sprintf(`{"state":"open","ts":%d}`, now.Unix())), 0o600)).
			To(gomega.Succeed())
		cfg := Config{ToolMarkerDir: dir, inFlight: newInFlightCache()}
		ctx := context.Background()

		gomega.Expect(SessionInFlight(ctx, cfg, "s1", nil, now)).To(gomega.BeTrue())
		gomega.Expect(os.Remove(path)).To(gomega.Succeed())
		gomega.Expect(SessionInFlight(ctx, cfg, "s1", nil, now)).
			To(gomega.BeTrue(), "same pass answers from the cache")
		cfg.inFlight = newInFlightCache()
		gomega.Expect(SessionInFlight(ctx, cfg, "s1", nil, now)).
			To(gomega.BeFalse(), "next pass reads the filesystem")
	})
})
