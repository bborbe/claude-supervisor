// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface_test

import (
	"encoding/json"

	"github.com/onsi/gomega"
)

// setOf builds the set-shaped argument the quiet-session predicate takes.
//
// It lives here rather than beside the gate specs because three chunks use it
// and the chunk that needs it first must not depend on a later one.
func setOf(ids []string) map[string]struct{} {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

// transcriptJSONL renders assistant text blocks as the JSONL a transcript file
// holds, so a spec can drive the closer reader with a real-shaped input rather
// than a hand-built string.
func transcriptJSONL(blocks []string) string {
	out := ""
	for _, block := range blocks {
		line, err := json.Marshal(map[string]any{
			"type":    "assistant",
			"message": map[string]any{"content": []map[string]string{{"type": "text", "text": block}}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		out += string(line) + "\n"
	}
	return out
}
