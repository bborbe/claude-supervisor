// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("VaultAPIAnchorReader", func() {
	// A goal that anchors a manager is usually not itself eligible to open, so the
	// filtered rows would answer "nothing anchors this" — ListAll is load-bearing.
	ginkgo.It("finds a session anchored to a goal that is not itself eligible", func() {
		reader := VaultAPIAnchorReader{Client: fakeVaultAPI{all: map[string][]VaultAPIRow{
			"goal": {{ID: "g1", SessionID: "s1", Status: "in_progress"}},
		}}}
		anchored, err := reader.AnchoredSessions(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(anchored).To(gomega.HaveKey("s1"))
	})

	ginkgo.It("omits a session no page names", func() {
		reader := VaultAPIAnchorReader{Client: fakeVaultAPI{all: map[string][]VaultAPIRow{
			"task": {{ID: "t1", SessionID: "other", Status: "in_progress"}},
		}}}
		anchored, err := reader.AnchoredSessions(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(anchored).NotTo(gomega.HaveKey("s1"))
	})

	// A terminal page still names the session but offers it no next subtask, so the
	// wake would be as unactionable as one to an unanchored session.
	ginkgo.It("omits a session whose only anchor is terminal", func() {
		reader := VaultAPIAnchorReader{Client: fakeVaultAPI{all: map[string][]VaultAPIRow{
			"task": {{ID: "t1", SessionID: "s1", Status: "completed"}},
		}}}
		anchored, err := reader.AnchoredSessions(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(anchored).NotTo(gomega.HaveKey("s1"))
	})

	// The empty-success path must not read as "nothing anchors anything": that would
	// dark-fleet every session with no error to notice.
	ginkgo.It("refuses an index that served no rows at all", func() {
		reader := VaultAPIAnchorReader{Client: fakeVaultAPI{}}
		_, err := reader.AnchoredSessions(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	// A partial answer must never read as a complete one: the caller fails open,
	// and an error is what tells it the question was not answered.
	ginkgo.It("returns the read error rather than a partial set", func() {
		reader := VaultAPIAnchorReader{Client: fakeVaultAPI{err: errors.New("boom")}}
		_, err := reader.AnchoredSessions(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses when no client is wired", func() {
		_, err := VaultAPIAnchorReader{}.AnchoredSessions(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	// The check reads two fields (the session a row names and its status); the
	// unfiltered full rows were the expensive download. The fake blanks any field
	// the projection did not name, so a missing field would drop the anchor.
	ginkgo.It("asks for the minimal projection rather than the whole row", func() {
		asked := map[string][]string{}
		reader := VaultAPIAnchorReader{Client: recordingFieldsVaultAPI{
			fakeVaultAPI: fakeVaultAPI{all: map[string][]VaultAPIRow{
				"goal": {{ID: "g1", SessionID: "s1", Status: "in_progress"}},
			}},
			asked: asked,
		}}

		anchored, err := reader.AnchoredSessions(context.Background())

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(anchored).To(gomega.HaveKey("s1"))
		for _, kind := range []string{"task", "goal", "topic"} {
			gomega.Expect(asked[kind]).To(gomega.Equal([]string{"claude_session_id", "status"}))
		}
	})
})

// recordingFieldsVaultAPI records the field lists ListFields was asked for, so a
// spec can pin the projection the reader requests.
type recordingFieldsVaultAPI struct {
	fakeVaultAPI
	asked map[string][]string
}

func (r recordingFieldsVaultAPI) ListFields(
	ctx context.Context, kind string, fields []string,
) ([]VaultAPIRow, error) {
	r.asked[kind] = append([]string(nil), fields...)
	return r.fakeVaultAPI.ListFields(ctx, kind, fields)
}
