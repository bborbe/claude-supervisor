// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("WriteAnswerMarker", func() {
	const producer = "9ef73430-a360-4147-b6c8-42fabce0a4bb"

	var (
		ctx context.Context
		dir string
		now libtime.DateTime
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv(AnswerMarkerDirEnv, dir)
		now = libtime.DateTime(time.Unix(1_800_000_000, 0).UTC())
	})

	ginkgo.It("writes the file the hook reads, under the reader's key names", func() {
		err := WriteAnswerMarker(ctx, producer, "mgr-1", AnswererKindManager, now)
		gomega.Expect(err).To(gomega.BeNil())

		body, err := os.ReadFile(filepath.Join(dir, producer+".answer.json"))
		gomega.Expect(err).To(gomega.BeNil())

		var record map[string]any
		gomega.Expect(json.Unmarshal(body, &record)).To(gomega.Succeed())
		gomega.Expect(record["answerer_kind"]).To(gomega.Equal("manager"))
		gomega.Expect(record["answerer_session"]).To(gomega.Equal("mgr-1"))
		// Epoch SECONDS. A millisecond value reads as ~50 000 years ahead, which the
		// hook rejects as future-dated — silently, so the marker would read as absent.
		gomega.Expect(record["ts"]).To(gomega.Equal(float64(1_800_000_000)))
	})

	ginkgo.It("refuses a producer id that is not a bare filename", func() {
		err := WriteAnswerMarker(ctx, "../escape", "mgr-1", AnswererKindManager, now)
		gomega.Expect(err).NotTo(gomega.BeNil())
	})

	ginkgo.It("does nothing for an empty producer", func() {
		gomega.Expect(
			WriteAnswerMarker(ctx, "", "mgr-1", AnswererKindManager, now),
		).To(gomega.Succeed())
	})
})

var _ = ginkgo.Describe("parkToolDefinitions", func() {
	ginkgo.It("lets a manager name the selection for a question park", func() {
		var definition map[string]any
		for _, raw := range parkToolDefinitions() {
			entry, ok := raw.(map[string]any)
			if !ok || entry["name"] != ToolAnswerPermission {
				continue
			}
			definition = entry
		}
		gomega.Expect(definition).NotTo(gomega.BeNil())

		schema, ok := definition["inputSchema"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		props, ok := schema["properties"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(props).To(gomega.HaveKey("answers"))
	})
})
