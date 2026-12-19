// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package menufooter_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/managerrule"
	"github.com/bborbe/claude-supervisor/pkg/menufooter"
)

type captured struct {
	Out string `json:"out"`
	Err string `json:"err"`
	RC  int    `json:"rc"`
}

var _ = Describe("manager-menu-footer CLI parity", func() {
	var fixture map[string]captured

	BeforeEach(func() {
		raw, err := os.ReadFile(filepath.Join("testdata", "cli.json"))
		Expect(err).To(BeNil())
		fixture = map[string]captured{}
		Expect(json.Unmarshal(raw, &fixture)).To(Succeed())
	})

	run := func(args []string, deps menufooter.MainDeps) captured {
		var out, errOut bytes.Buffer
		deps.Stdout = &out
		deps.Stderr = &errOut
		rc := menufooter.Main(args, deps)
		return captured{Out: out.String(), Err: errOut.String(), RC: rc}
	}

	It("matches self-test and fixture outputs", func() {
		Expect(run([]string{"--self-test"}, menufooter.MainDeps{})).To(Equal(fixture["self_test"]))

		yes := filepath.Join(GinkgoT().TempDir(), "yes.txt")
		Expect(os.WriteFile(yes, []byte("some text\nEnter to select · Esc to cancel\n"), 0o644)).To(Succeed())
		no := filepath.Join(GinkgoT().TempDir(), "no.txt")
		Expect(os.WriteFile(no, []byte("AskUserQuestion\n"), 0o644)).To(Succeed())

		Expect(run([]string{"--fixture", yes}, menufooter.MainDeps{})).To(Equal(replacePath(fixture["fixture_yes"], "/tmp/mmf-yes.txt", yes)))
		Expect(run([]string{"--fixture", yes, "--json"}, menufooter.MainDeps{})).To(Equal(replacePath(fixture["fixture_yes_json"], "/tmp/mmf-yes.txt", yes)))
		Expect(run([]string{"--fixture", no}, menufooter.MainDeps{})).To(Equal(replacePath(fixture["fixture_no"], "/tmp/mmf-no.txt", no)))
		Expect(run([]string{"--fixture", no, "--json"}, menufooter.MainDeps{})).To(Equal(replacePath(fixture["fixture_no_json"], "/tmp/mmf-no.txt", no)))

		missing := filepath.Join(GinkgoT().TempDir(), "nope.txt")
		Expect(run([]string{"--fixture", missing}, menufooter.MainDeps{})).To(Equal(replacePath(fixture["missing_fixture"], "/tmp/nope.txt", missing)))
	})

	It("exits 0 with an empty sweep when a valid fleet has zero manager panes", func() {
		deps := menufooter.MainDeps{
			Context:     context.Background(),
			PaneList:    func() (map[string]string, string) { return map[string]string{}, "" },
			ReadPane:    func(string) ([]string, bool) { return nil, true },
			Index:       func(context.Context) *fleetboard.VaultIndex { return fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{}) },
			SessionsDir: func() string { return GinkgoT().TempDir() },
			ManagerArm:  func(map[string]any, *fleetboard.VaultIndex) managerrule.Arm { return "" },
		}
		got := run(nil, deps)
		Expect(got.RC).To(Equal(0))
		Expect(got.Out).To(ContainSubstring("manager panes read: 0"))
		gotJSON := run([]string{"--json"}, deps)
		Expect(gotJSON.RC).To(Equal(0))
		Expect(gotJSON.Out).To(ContainSubstring(`"manager_panes": 0`))
		Expect(gotJSON.Out).To(ContainSubstring(`"rows": []`))
	})

	It("calls the pane list once on a failure and reports timeout wording", func() {
		calls := 0
		deps := menufooter.MainDeps{
			PaneList: func() (map[string]string, string) {
				calls++
				return nil, "timeout"
			},
		}
		got := run(nil, deps)
		Expect(got.RC).To(Equal(1))
		Expect(calls).To(Equal(1))
		Expect(got.Err).To(ContainSubstring("within 120 s then 30 s"))
	})

	It("matches the live sweep and JSON render", func() {
		dir := GinkgoT().TempDir()
		for name, body := range map[string]string{
			"s1.json": `{"sessionId":"s1","name":"Foo Topic Manager"}`,
			"s2.json": `{"sessionId":"s2","name":"Bar Goal Manager"}`,
			"s3.json": `{"sessionId":"s3","name":"Other Manager"}`,
			"s4.json": `{"sessionId":"s4","name":"Just A Task"}`,
		} {
			Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)).To(Succeed())
		}
		index := fleetboard.NewVaultIndex(fleetboard.VaultIndexInput{
			Topics: []string{"Foo Topic"}, Goals: []string{"Bar Goal"},
		})
		deps := menufooter.MainDeps{
			Context: context.Background(),
			PaneList: func() (map[string]string, string) {
				return map[string]string{
					"101": "Foo Topic Manager", "102": "Bar Goal Manager",
					"103": "Other Manager", "104": "Just A Task",
				}, ""
			},
			ReadPane: func(paneID string) ([]string, bool) {
				switch paneID {
				case "101":
					return []string{"Enter to select · Esc to cancel"}, true
				case "102":
					return []string{"ordinary text"}, true
				case "103":
					return []string{"Enter to select"}, true
				default:
					return []string{"other"}, true
				}
			},
			Index:       func(context.Context) *fleetboard.VaultIndex { return index },
			SessionsDir: func() string { return dir },
			ManagerArm: func(entry map[string]any, _ *fleetboard.VaultIndex) managerrule.Arm {
				switch entry["name"] {
				case "Foo Topic Manager", "Bar Goal Manager":
					return managerrule.ArmName
				case "Other Manager":
					return managerrule.ArmColour
				}
				return ""
			},
		}
		Expect(run(nil, deps)).To(Equal(fixture["live"]))
		Expect(run([]string{"--json"}, deps)).To(Equal(fixture["live_json"]))
	})
})

func replacePath(c captured, old, replacement string) captured {
	c.Out = strings.ReplaceAll(c.Out, old, replacement)
	c.Err = strings.ReplaceAll(c.Err, old, replacement)
	return c
}
