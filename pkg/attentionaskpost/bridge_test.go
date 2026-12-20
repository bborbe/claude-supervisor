// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
	"github.com/bborbe/claude-supervisor/pkg/sessionscope"
)

type bridgeVaultLister struct{ vaults []pkg.Vault }

func (l bridgeVaultLister) List(context.Context) ([]pkg.Vault, error) { return l.vaults, nil }

type bridgeFailingLister struct{}

func (bridgeFailingLister) List(context.Context) ([]pkg.Vault, error) {
	return nil, errors.New("vault list unavailable")
}

type bridgeVaultAPI struct{ goalRow pkg.VaultAPIRow }

func (f bridgeVaultAPI) ListFields(
	_ context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	if kind == "goal" {
		return []pkg.VaultAPIRow{f.goalRow}, nil
	}
	return nil, nil
}

func (f bridgeVaultAPI) Page(_ context.Context, kind, _, _ string) (pkg.VaultAPIPage, error) {
	if kind == "goal" {
		return pkg.VaultAPIPage{Body: "---\npage_type: goal\n---\n# Goal A\n"}, nil
	}
	return pkg.VaultAPIPage{}, nil
}

// bridgeSelfGoalsPayloads is the stub stdout each captured `_self_goals` case
// fed the frozen Python (the fixture's `call` names the same payload). The two
// empty payloads are the failure cases: a non-zero exit and a missing sibling
// both mean `_run_script` returned None, so nothing is parsed.
var bridgeSelfGoalsPayloads = map[string]string{
	"self-goals-two":             `{"self_goals": ["Goal A", "Goal B"]}`,
	"self-goals-filtered":        `{"self_goals": ["", "Goal A", 7, null, "Goal B"]}`,
	"self-goals-invalid-json":    "not-json",
	"self-goals-nonzero-exit":    "",
	"self-goals-missing-sibling": "",
	"self-goals-non-list":        `{"self_goals": "Goal A"}`,
	"self-goals-non-object":      `["Goal A"]`,
	"self-goals-whitespace-kept": `{"self_goals": ["  ", "Goal A"]}`,
}

var _ = ginkgo.Describe("slice-6 bridge parity fixtures", func() {
	ginkgo.It("replays every captured slice-6 case", func() {
		raw, err := os.ReadFile(filepath.Join(
			"..", "..", "testdata", "attentionaskpost", "bridge", "fixtures.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		}
		gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
		byName := map[string]json.RawMessage{}
		for _, c := range cases {
			byName[c.Name] = c.Value
		}
		for name, payload := range bridgeSelfGoalsPayloads {
			var want []string
			gomega.Expect(json.Unmarshal(byName[name], &want)).To(gomega.Succeed(), name)
			gomega.Expect(attentionaskpost.ParseSelfGoals(payload)).To(gomega.Equal(want), name)
		}
		// The missing sibling and the non-zero exit are the bridge's failure
		// contract: SelfGoalsWith returns an empty slice, never an error.
		empty := attentionaskpost.SelfGoalsWith(context.Background(), "p", sessionscope.Options{
			VaultLister: bridgeFailingLister{}, VaultsRoot: ginkgo.GinkgoT().TempDir(),
		})
		gomega.Expect(empty).To(gomega.BeEmpty())

		var worker, goal, emptySession string
		gomega.Expect(json.Unmarshal(byName["producer-kind-declared-worker"], &worker)).To(gomega.Succeed())
		gomega.Expect(json.Unmarshal(byName["producer-kind-declared-goal"], &goal)).To(gomega.Succeed())
		gomega.Expect(json.Unmarshal(byName["producer-kind-empty-session"], &emptySession)).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.ProducerKindFor(context.Background(), "p", "worker")).
			To(gomega.Equal(worker))
		gomega.Expect(attentionaskpost.ProducerKindFor(context.Background(), "p", "goal")).
			To(gomega.Equal(goal))
		gomega.Expect(attentionaskpost.ProducerKindFor(context.Background(), "", "session")).
			To(gomega.Equal(emptySession))

		var loaded, memoized bool
		gomega.Expect(json.Unmarshal(byName["session-role-loaded"], &loaded)).To(gomega.Succeed())
		gomega.Expect(json.Unmarshal(byName["session-role-memoized"], &memoized)).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.SessionRole() != nil).To(gomega.Equal(loaded))
		gomega.Expect(attentionaskpost.SessionRole() == attentionaskpost.SessionRole()).
			To(gomega.Equal(memoized))
	})

	// Held-out cases: not in fixtures.json. Expected values captured from the
	// frozen Python at the same pin (a4561d23e).
	ginkgo.It("replays held-out cases captured from the same pin", func() {
		gomega.Expect(attentionaskpost.ParseSelfGoals(`{"self_goals": ["Held Out", 5, ""]}`)).
			To(gomega.Equal([]string{"Held Out"}))
		gomega.Expect(attentionaskpost.ParseSelfGoals(`{"self_goals": [" "], "other": 1}`)).
			To(gomega.Equal([]string{" "}))
		gomega.Expect(attentionaskpost.ParseSelfGoals(`{"self_goals": ["a", "b"], "self_topics": ["t"]}`)).
			To(gomega.Equal([]string{"a", "b"}))
		gomega.Expect(attentionaskpost.ProducerKindFor(context.Background(), "x", "manager")).
			To(gomega.Equal("manager"))
	})

	ginkgo.It("resolves self goals through the in-process session-scope", func() {
		root := ginkgo.GinkgoT().TempDir()
		opts := sessionscope.Options{
			VaultLister: bridgeVaultLister{vaults: []pkg.Vault{{Name: "v", Path: root}}},
			VaultAPI: bridgeVaultAPI{goalRow: pkg.VaultAPIRow{
				ID: "Goal A", Title: "Goal A", Path: "24 Goals/Goal A.md",
				Vault: "v", SessionID: "p",
			}},
		}
		gomega.Expect(attentionaskpost.SelfGoalsWith(context.Background(), "p", opts)).
			To(gomega.Equal([]string{"Goal A"}))
	})
})
