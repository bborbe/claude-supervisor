// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// writeTranscript writes one assistant text block and returns the path.
func writeTranscript(dir, name, text string) string {
	path := filepath.Join(dir, name)
	line := `{"type":"assistant","message":{"content":[{"type":"text","text":` +
		quote(text) + `}]}}` + "\n"
	gomega.Expect(os.WriteFile(path, []byte(line), 0o600)).To(gomega.Succeed())
	return path
}

// quote is a minimal JSON string encoder for the fixtures above.
func quote(s string) string {
	out := `"`
	for _, r := range s {
		switch r {
		case '"':
			out += `\"`
		case '\\':
			out += `\\`
		case '\n':
			out += `\n`
		default:
			out += string(r)
		}
	}
	return out + `"`
}

var _ = ginkgo.Describe("classifying a session's cause of death", func() {
	var (
		dir     string
		noStore = fakeStore{}
	)

	ginkgo.BeforeEach(func() { dir = ginkgo.GinkgoT().TempDir() })

	// An absent transcript is its own signal, checked FIRST: "the file is not
	// there" must never be read as "the file says nothing".
	ginkgo.It("is undetermined when the transcript is absent", func() {
		branch, detail := managerfleet.Classify("", "cli", "sid", noStore.get)
		gomega.Expect(branch).To(gomega.Equal(managerfleet.CloseUndetermined))
		gomega.Expect(detail).To(gomega.Equal("(no transcript)"))
	})

	ginkgo.It("is mid-work when the block carries no closer", func() {
		path := writeTranscript(dir, "t.jsonl", "just working on it")
		branch, detail := managerfleet.Classify(path, "cli", "sid", noStore.get)
		gomega.Expect(branch).To(gomega.Equal(managerfleet.CloseMidWork))
		gomega.Expect(detail).To(gomega.Equal("(none)"))
	})

	ginkgo.It("is mid-work for a nothing closer", func() {
		path := writeTranscript(dir, "t.jsonl", "👤 You: nothing")
		branch, detail := managerfleet.Classify(path, "cli", "sid", noStore.get)
		gomega.Expect(branch).To(gomega.Equal(managerfleet.CloseMidWork))
		gomega.Expect(detail).To(gomega.Equal("nothing"))
	})

	// A parked wait names the event that resumes it, so there is nothing for the
	// operator to answer — it must not read as an open gate.
	ginkgo.It("is mid-work for a parked later-on closer", func() {
		path := writeTranscript(dir, "t.jsonl", "👤 You: later (on card answered): re-run")
		branch, _ := managerfleet.Classify(path, "cli", "sid", noStore.get)
		gomega.Expect(branch).To(gomega.Equal(managerfleet.CloseMidWork))
	})

	// A pane-backed session can always be answered — the operator types into it.
	ginkgo.It("is gate-held for a pane-backed session", func() {
		path := writeTranscript(dir, "t.jsonl", "👤 You: approve the deploy")
		branch, detail := managerfleet.Classify(path, "cli", "sid", noStore.get)
		gomega.Expect(branch).To(gomega.Equal(managerfleet.CloseGateHeld))
		gomega.Expect(detail).To(gomega.Equal("approve the deploy"))
	})

	ginkgo.It("is gate-unanswerable for a headless session with no card", func() {
		path := writeTranscript(dir, "t.jsonl", "👤 You: approve the deploy")
		store := fakeStore{"/api/1.0/attention?limit=1000": []any{}}
		branch, _ := managerfleet.Classify(path, "sdk-cli", "sid", store.get)
		gomega.Expect(branch).To(gomega.Equal(managerfleet.CloseGateUnanswerable))
	})

	ginkgo.It("is gate-held for a headless session with an open card of its own", func() {
		path := writeTranscript(dir, "t.jsonl", "👤 You: approve the deploy")
		store := fakeStore{"/api/1.0/attention?limit=1000": []any{
			map[string]any{"producer_id": "sid", "state": "open", "answer_mechanism": "timer"},
		}}
		branch, _ := managerfleet.Classify(path, "sdk-cli", "sid", store.get)
		gomega.Expect(branch).To(gomega.Equal(managerfleet.CloseGateHeld))
	})
})
