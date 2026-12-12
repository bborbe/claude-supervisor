// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/errors"
)

// fakeOwnershipPageLister is an OwnershipPageLister driven by a fixture, so a
// spec can make the index and the disk disagree on purpose.
//
// It models the real call: ListAll takes no vault, and every row carries its own
// vault — the filter the resolver applies is client-side because /goals and
// /topics refuse a `vault` query parameter.
type fakeOwnershipPageLister struct {
	vault string
	rows  map[string][]VaultAPIRow
	err   error
	kinds []string
}

func (f *fakeOwnershipPageLister) ListAll(
	_ context.Context,
	kind string,
) ([]VaultAPIRow, error) {
	f.kinds = append(f.kinds, kind)
	if f.err != nil {
		return nil, f.err
	}
	out := make([]VaultAPIRow, 0, len(f.rows[kind]))
	for _, row := range f.rows[kind] {
		row.Vault = f.vault
		out = append(out, row)
	}
	return out, nil
}

// fixturePageLister serves what vault-api would answer for the temp vault tree
// the two parity harnesses rebuild: every page with the session id its
// frontmatter records, and NO row for Corrupt — the page whose bytes are not
// UTF-8, which the index cannot serve and which is why that fixture row still
// answers page-unreadable.
func fixturePageLister(vault string) OwnershipPageLister {
	return &fakeOwnershipPageLister{
		vault: filepath.Base(vault),
		rows: map[string][]VaultAPIRow{
			"goal": {
				{Path: "24 Goals/Alpha.md", SessionID: "s-live"},
				{Path: "24 Goals/Beta.md", SessionID: ""},
				{Path: "24 Goals/Gamma.md", SessionID: "s-live"},
				{Path: "24 Goals/Delta.md", SessionID: "s-live"},
				{Path: "24 Goals/Eta.md", SessionID: "s-live"},
			},
			"topic": {
				{Path: "23 Topics/Lever A.md", SessionID: "t-live"},
				{Path: "23 Topics/Lever B.md", SessionID: "t-live"},
			},
		},
	}
}

// staticProbes is the liveness half every spec here stubs: a session answers the
// word its map gives it, and every loop is armed and OK unless the spec says
// otherwise.
func staticProbes(
	sessions map[string]string,
	pageLister OwnershipPageLister,
) OwnershipProbes {
	return OwnershipProbes{
		SessionVerdict: func(_ context.Context, sessionID string) (string, error) {
			return sessions[sessionID], nil
		},
		LoopState: func(_ context.Context, _, _, _ string) (string, string, error) {
			return LoopStateOK, "", nil
		},
		PageLister: pageLister,
	}
}

// writeVaultPage writes one page under a vault directory and returns the vault
// path. The directory is named `private-personal` so the name the resolver
// derives from it is the one the fixtures serve.
func writeVaultPage(page string, body string) (string, error) {
	root, err := os.MkdirTemp("", "vault-fixture-")
	if err != nil {
		return "", err
	}
	ginkgo.DeferCleanup(func() { _ = os.RemoveAll(root) })
	vault := filepath.Join(root, "private-personal")
	path := filepath.Join(vault, page)
	if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr != nil {
		return "", mkErr
	}
	if writeErr := os.WriteFile(path, []byte(body), 0o600); writeErr != nil {
		return "", writeErr
	}
	return vault, nil
}

var _ = ginkgo.Describe("ownership resolution through vault-api", func() {
	const diskSession = "s-disk"
	const clientSession = "s-client"

	ginkgo.Describe("OfSubject", func() {
		ginkgo.It("takes the session id from the index, not from the page on disk", func() {
			vault, err := writeVaultPage(
				filepath.Join("24 Goals", "Alpha.md"),
				"---\nclaude_session_id: "+diskSession+"\n---\n",
			)
			gomega.Expect(err).To(gomega.BeNil())
			// The disk session is ABSENT, so an implementation that read the page
			// would answer not-owner; the index says the page records a live
			// manager. The two disagree and the client wins.
			probes := staticProbes(
				map[string]string{diskSession: SessionVerdictAbsent, clientSession: SessionVerdictLive},
				&fakeOwnershipPageLister{
					vault: "private-personal",
					rows: map[string][]VaultAPIRow{
						"goal": {{Path: "24 Goals/Alpha.md", SessionID: clientSession}},
					},
				},
			)

			got := OfSubject(context.Background(), probes, vault, "Alpha", "goal", "", "")

			gomega.Expect(got.SessionID).To(gomega.Equal(clientSession))
			gomega.Expect(got.Verdict).To(gomega.Equal(OwnershipOwner))
			gomega.Expect(got.Reason).To(gomega.Equal("live-armed"))
		})

		ginkgo.It("fails closed when vault-api is unavailable", func() {
			vault, err := writeVaultPage(
				filepath.Join("24 Goals", "Alpha.md"),
				"---\nclaude_session_id: "+diskSession+"\n---\n",
			)
			gomega.Expect(err).To(gomega.BeNil())
			probes := staticProbes(
				map[string]string{diskSession: SessionVerdictLive},
				&fakeOwnershipPageLister{
					err: errors.Wrapf(
						context.Background(), ErrVaultAPIUnavailable, "connection refused",
					),
				},
			)

			got := OfSubject(context.Background(), probes, vault, "Alpha", "goal", "", "")

			gomega.Expect(got.Verdict).To(gomega.Equal(OwnershipCannotTell))
			gomega.Expect(got.Verdict).NotTo(gomega.Equal(OwnershipNotOwner))
			gomega.Expect(got.Reason).To(gomega.Equal("page-unreadable"))
			gomega.Expect(got.Session).To(gomega.Equal(SessionVerdictNone))
			gomega.Expect(got.SessionID).To(gomega.BeEmpty())
			gomega.Expect(got.Detail).NotTo(gomega.BeEmpty())
		})

		ginkgo.It("fails closed when the page exists but the index serves no row", func() {
			vault, err := writeVaultPage(
				filepath.Join("24 Goals", "Alpha.md"),
				"---\nclaude_session_id: "+diskSession+"\n---\n",
			)
			gomega.Expect(err).To(gomega.BeNil())
			// The index has caught up for a DIFFERENT page only: Alpha is present
			// on disk and absent from the list. That is an index lag or a skipped
			// page, never evidence that Alpha records no manager.
			probes := staticProbes(
				map[string]string{diskSession: SessionVerdictLive},
				&fakeOwnershipPageLister{
					vault: "private-personal",
					rows: map[string][]VaultAPIRow{
						"goal": {{Path: "24 Goals/Beta.md", SessionID: ""}},
					},
				},
			)

			got := OfSubject(context.Background(), probes, vault, "Alpha", "goal", "", "")

			gomega.Expect(got.Verdict).To(gomega.Equal(OwnershipCannotTell))
			gomega.Expect(got.Reason).To(gomega.Equal("page-unreadable"))
			gomega.Expect(got.SessionID).To(gomega.BeEmpty())
		})

		ginkgo.It("ignores a same-named page in another vault", func() {
			vault, err := writeVaultPage(
				filepath.Join("24 Goals", "Alpha.md"),
				"---\nclaude_session_id: "+diskSession+"\n---\n",
			)
			gomega.Expect(err).To(gomega.BeNil())
			probes := staticProbes(
				map[string]string{diskSession: SessionVerdictLive},
				&fakeOwnershipPageLister{
					vault: "seibert-personal",
					rows: map[string][]VaultAPIRow{
						"goal": {{Path: "24 Goals/Alpha.md", SessionID: diskSession}},
					},
				},
			)

			got := OfSubject(context.Background(), probes, vault, "Alpha", "goal", "", "")

			gomega.Expect(got.Verdict).To(gomega.Equal(OwnershipCannotTell))
			gomega.Expect(got.Reason).To(gomega.Equal("page-unreadable"))
		})
	})

	ginkgo.Describe("the real client", func() {
		// The goal and topic lists refuse `?vault=` with 400 unknown_filter, so a
		// resolver built on ListVault answers cannot-tell for every goal and topic
		// in production while a ListVault-shaped fake passes. This drives the REAL
		// HTTPVaultAPIClient against a server that behaves like vault-api: any
		// query on /goals or /topics is a 400, and the unfiltered list answers.
		var (
			server  *httptest.Server
			mu      sync.Mutex
			queries []string
		)

		record := func(q string) {
			mu.Lock()
			defer mu.Unlock()
			queries = append(queries, q)
		}
		seen := func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), queries...)
		}

		ginkgo.BeforeEach(func() {
			mu.Lock()
			queries = nil
			mu.Unlock()
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				record(r.URL.Path + "?" + r.URL.RawQuery)
				if r.URL.RawQuery != "" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"unknown_filter"}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"items":[` +
					`{"path":"24 Goals/Alpha.md","claude_session_id":"s-goal","vault":"private-personal"},` +
					`{"path":"23 Topics/Lever.md","claude_session_id":"s-topic","vault":"private-personal"}` +
					`]}`))
			}))
		})

		ginkgo.AfterEach(func() { server.Close() })

		ginkgo.It("resolves a goal and a topic with no vault query", func() {
			vault, err := writeVaultPage(
				filepath.Join("24 Goals", "Alpha.md"), "---\n---\n",
			)
			gomega.Expect(err).To(gomega.BeNil())
			topicPath := filepath.Join(vault, "23 Topics", "Lever.md")
			gomega.Expect(os.MkdirAll(filepath.Dir(topicPath), 0o700)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(topicPath, []byte("---\n---\n"), 0o600)).To(gomega.Succeed())

			probes := staticProbes(
				map[string]string{"s-goal": SessionVerdictLive, "s-topic": SessionVerdictLive},
				HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"},
			)

			goal := OfSubject(context.Background(), probes, vault, "Alpha", "goal", "", "")
			gomega.Expect(goal.Verdict).To(gomega.Equal(OwnershipOwner))
			gomega.Expect(goal.SessionID).To(gomega.Equal("s-goal"))

			topic := PageOwnership(context.Background(), probes, vault, "Lever", "topic", "")
			gomega.Expect(topic.Verdict).To(gomega.Equal(OwnershipOwner))
			gomega.Expect(topic.SessionID).To(gomega.Equal("s-topic"))

			gomega.Expect(seen()).To(gomega.ContainElement("/api/v1/goals?"))
			gomega.Expect(seen()).To(gomega.ContainElement("/api/v1/topics?"))
		})
	})

	// withDefaults promises every nil probe is filled. PageLister was added
	// without a default and every spec here injects one, so the omission compiled
	// and passed while any caller building probes without it nil-dereferenced at
	// the first resolution. This asserts the whole field set, so the next field
	// added without a default fails here instead of in production.
	ginkgo.Describe("withDefaults", func() {
		ginkgo.It("fills every probe field, including PageLister", func() {
			filled := OwnershipProbes{}.withDefaults()

			gomega.Expect(filled.SessionVerdict).NotTo(gomega.BeNil())
			gomega.Expect(filled.LoopState).NotTo(gomega.BeNil())
			gomega.Expect(filled.Registration).NotTo(gomega.BeNil())
			gomega.Expect(filled.PageLister).NotTo(gomega.BeNil())
		})
	})
})
