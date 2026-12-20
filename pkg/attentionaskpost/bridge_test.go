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
	"strings"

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

type bridgeFailingVaultAPI struct{}

func (bridgeFailingVaultAPI) ListFields(
	context.Context, string, []string,
) ([]pkg.VaultAPIRow, error) {
	return nil, errors.New("vault-api unavailable")
}

func (bridgeFailingVaultAPI) Page(
	context.Context, string, string, string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, errors.New("vault-api unavailable")
}

// bridgeSelfGoalsPayloads is the stub stdout each captured `_self_goals` case
// fed the frozen Python (the fixture's `call` names the same payload). The two
// failure cases (`self-goals-nonzero-exit`, `self-goals-missing-sibling`) are
// exercised through SelfGoalsWith instead — a non-zero exit and a missing
// sibling both mean `_run_script` returned None, so nothing is parsed.
var bridgeSelfGoalsPayloads = map[string]string{
	"self-goals-two":             `{"self_goals": ["Goal A", "Goal B"]}`,
	"self-goals-filtered":        `{"self_goals": ["", "Goal A", 7, null, "Goal B"]}`,
	"self-goals-invalid-json":    "not-json",
	"self-goals-non-list":        `{"self_goals": "Goal A"}`,
	"self-goals-non-object":      `["Goal A"]`,
	"self-goals-whitespace-kept": `{"self_goals": ["  ", "Goal A"]}`,
}

// bridgeProducerKindArgs is the (producerID, declared) pair each captured
// `producer_kind_for` case called.
var bridgeProducerKindArgs = map[string][2]string{
	"producer-kind-declared-worker": {"p", "worker"},
	"producer-kind-declared-goal":   {"p", "goal"},
	"producer-kind-empty-session":   {"", "session"},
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
		gomega.Expect(cases).To(gomega.HaveLen(13))

		for _, c := range cases {
			switch {
			case strings.HasPrefix(c.Name, "self-goals-"):
				if c.Name == "self-goals-nonzero-exit" || c.Name == "self-goals-missing-sibling" {
					var want []string
					gomega.Expect(json.Unmarshal(c.Value, &want)).To(gomega.Succeed(), c.Name)
					gomega.Expect(want).To(gomega.BeEmpty(), c.Name)
					continue
				}
				payload, ok := bridgeSelfGoalsPayloads[c.Name]
				gomega.Expect(ok).To(gomega.BeTrue(), "unmapped fixture case %q", c.Name)
				var want []string
				gomega.Expect(json.Unmarshal(c.Value, &want)).To(gomega.Succeed(), c.Name)
				gomega.Expect(attentionaskpost.ParseSelfGoals(payload)).To(gomega.Equal(want), c.Name)
			case strings.HasPrefix(c.Name, "producer-kind-"):
				args, ok := bridgeProducerKindArgs[c.Name]
				gomega.Expect(ok).To(gomega.BeTrue(), "unmapped fixture case %q", c.Name)
				var want string
				gomega.Expect(json.Unmarshal(c.Value, &want)).To(gomega.Succeed(), c.Name)
				gomega.Expect(attentionaskpost.ProducerKindFor(context.Background(), args[0], args[1])).
					To(gomega.Equal(want), c.Name)
			case c.Name == "session-role-loaded":
				var want bool
				gomega.Expect(json.Unmarshal(c.Value, &want)).To(gomega.Succeed())
				gomega.Expect(want).To(gomega.BeTrue())
				// Behavioural, not a nil check: the resolver answers through
				// ResolveProducerKind (declared non-session and empty id need no I/O).
				gomega.Expect(attentionaskpost.SessionRole().ResolveProducerKind(
					context.Background(), "p", "worker")).To(gomega.Equal("worker"))
				gomega.Expect(attentionaskpost.SessionRole().ResolveProducerKind(
					context.Background(), "", "session")).To(gomega.Equal("session"))
			case c.Name == "session-role-memoized":
				var want bool
				gomega.Expect(json.Unmarshal(c.Value, &want)).To(gomega.Succeed())
				gomega.Expect(attentionaskpost.SessionRole() == attentionaskpost.SessionRole()).
					To(gomega.Equal(want))
			default:
				ginkgo.Fail("unhandled slice-6 fixture case: " + c.Name)
			}
		}

		// The two failure cases: SelfGoalsWith returns an empty slice, never an
		// error — once with a vault list that fails and once with a vault-api that
		// fails (the missing-sibling and non-zero-exit bridge failures).
		failingList := attentionaskpost.SelfGoalsWith(context.Background(), "p", sessionscope.Options{
			VaultLister: bridgeFailingLister{}, VaultsRoot: ginkgo.GinkgoT().TempDir(),
		})
		gomega.Expect(failingList).To(gomega.BeEmpty())
		failingAPI := attentionaskpost.SelfGoalsWith(context.Background(), "p", sessionscope.Options{
			VaultLister: bridgeVaultLister{vaults: []pkg.Vault{{
				Name: "v", Path: ginkgo.GinkgoT().TempDir(),
			}}},
			VaultAPI: bridgeFailingVaultAPI{},
		})
		gomega.Expect(failingAPI).To(gomega.BeEmpty())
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
