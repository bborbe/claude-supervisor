// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pluginversioncensus

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakePaneClient struct {
	texts  []string
	typed  []string
	onType func()
}

func (f *fakePaneClient) ReadText(_ context.Context, _ int, _ bool) (string, error) {
	if len(f.texts) == 0 {
		return "❯ ", nil
	}
	text := f.texts[0]
	if len(f.texts) > 1 {
		f.texts = f.texts[1:]
	}
	return text, nil
}

func (f *fakePaneClient) TypeText(_ context.Context, _ int, text string) error {
	f.typed = append(f.typed, text)
	if f.onType != nil {
		f.onType()
	}
	return nil
}

func writeReloadMarker(cacheDir, version string, pid int, mtime int64) {
	dir := filepath.Join(cacheDir, "claude-supervisor", "supervisor", version, ".in_use")
	Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
	path := filepath.Join(dir, strconv.Itoa(pid))
	Expect(os.WriteFile(path, nil, 0o644)).To(Succeed())
	stamp := time.Unix(mtime, 0)
	Expect(os.Chtimes(path, stamp, stamp)).To(Succeed())
}

var _ = Describe("reloadPaneWith", func() {
	It("types /reload-plugins through the pane routes and confirms the marker moved", func() {
		cacheDir := GinkgoT().TempDir()
		writeReloadMarker(cacheDir, "0.490.0", 1002, 2000)
		client := &fakePaneClient{texts: []string{"❯ "}}
		client.onType = func() { writeReloadMarker(cacheDir, "0.500.0", 1002, 3000) }
		pid := 1002
		result := reloadPaneWith(
			context.Background(), client, "7", &pid, cacheDir,
			"claude-supervisor", "supervisor", time.Now,
		)
		Expect(result.OK).To(BeTrue())
		Expect(result.Why).To(Equal("marker moved 0.490.0 → 0.500.0"))
		Expect(client.typed).To(Equal([]string{"/reload-plugins\r"}))
	})

	It("stops the readiness loop on a cancelled context instead of spinning", func() {
		cacheDir := GinkgoT().TempDir()
		writeReloadMarker(cacheDir, "0.490.0", 1002, 2000)
		client := &fakePaneClient{texts: []string{"still typing"}}
		pid := 1002
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		start := time.Now()
		result := reloadPaneWith(
			ctx, client, "7", &pid, cacheDir,
			"claude-supervisor", "supervisor", time.Now,
		)
		Expect(result.OK).To(BeFalse())
		Expect(result.Why).To(ContainSubstring("get-text failed: context canceled"))
		Expect(time.Since(start)).To(BeNumerically("<", 2*time.Second))
	})
})
