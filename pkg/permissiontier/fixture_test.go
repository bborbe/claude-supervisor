// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fixtureCase is one shared case from `server/permission-tier.fixtures.json`.
type fixtureCase struct {
	ID    string         `json:"id"`
	Tool  string         `json:"tool"`
	Input map[string]any `json:"input"`
	Tier  string         `json:"tier"`
	Form  *string        `json:"form"`
}

// loadFixture reads the shared fixture every classifier runs.
func loadFixture() []fixtureCase {
	raw, err := os.ReadFile("../../server/permission-tier.fixtures.json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var document struct {
		Cases []fixtureCase `json:"cases"`
	}
	gomega.Expect(json.Unmarshal(raw, &document)).To(gomega.Succeed())
	return document.Cases
}

// loadAllowlist reads the shipped manager allowlist.
func loadAllowlist() []AllowlistEntry {
	raw, err := os.ReadFile("../../server/manager-allowlist.json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var document struct {
		Entries []AllowlistEntry `json:"entries"`
	}
	gomega.Expect(json.Unmarshal(raw, &document)).To(gomega.Succeed())
	return document.Entries
}

var _ = ginkgo.Describe("the shared permission-tier fixture", func() {
	ginkgo.It("agrees with the Python on every case", func() {
		cases := loadFixture()
		entries := loadAllowlist()
		gomega.Expect(len(cases)).To(gomega.BeNumerically(">=", 200))
		agreed := 0
		for _, testCase := range cases {
			got := TierFor(testCase.Tool, testCase.Input, entries, Context{})
			gomega.Expect(got.Tier).To(gomega.Equal(testCase.Tier), "%s: %s", testCase.ID, got.Reason)
			if testCase.Form != nil {
				gomega.Expect(got.Form).NotTo(gomega.BeNil(), "%s", testCase.ID)
				gomega.Expect(*got.Form).To(gomega.Equal(*testCase.Form), "%s", testCase.ID)
			}
			agreed++
		}
		gomega.Expect(agreed).To(gomega.Equal(len(cases)))
	})
})

var _ = ginkgo.Describe("fail-closed behaviour", func() {
	ginkgo.It("refuses a truncated store payload", func() {
		payload := "Bash: echo " + strings.Repeat("x", PayloadCap-11)
		gomega.Expect(len(payload)).To(gomega.Equal(PayloadCap))
		got := TierForPayload(payload, nil, true)
		gomega.Expect(got.Tier).To(gomega.Equal("operator"))
		gomega.Expect(*got.Form).To(gomega.Equal("unverifiable"))
		gomega.Expect(got.Reason).To(gomega.Equal("payload truncated at the store cap"))
	})

	ginkgo.It("classifies a full payload the caller holds", func() {
		payload := "Bash: echo " + strings.Repeat("x", PayloadCap+400)
		got := TierForPayload(payload, nil, false)
		gomega.Expect(got.Tier).To(gomega.Equal("manager"))
		gomega.Expect(got.Reason).NotTo(gomega.Equal("payload truncated at the store cap"))
	})

	ginkgo.It("refuses a payload naming no tool", func() {
		got := TierForPayload("no tool here", nil, true)
		gomega.Expect(got.Tier).To(gomega.Equal("operator"))
		gomega.Expect(got.Reason).To(gomega.Equal("payload names no tool"))
	})

	ginkgo.It("needs the confinement for a confined allowlist entry", func() {
		entries := loadAllowlist()
		gomega.Expect(TierFor("Bash", map[string]any{"command": "make test"}, entries, Context{}).Tier).
			To(gomega.Equal("manager"))
		gomega.Expect(TierFor("Bash", map[string]any{"command": "make test"}, entries,
			Context{RunnerConfigClean: true}).Tier).To(gomega.Equal("allowlist"))
	})
})

var _ = ginkgo.Describe("brace expansion", func() {
	classify := func(cmd string) Verdict {
		return TierFor("Bash", map[string]any{"command": cmd}, loadAllowlist(), Context{})
	}

	ginkgo.It("refuses an unquoted brace list", func() {
		for _, cmd := range []string{
			"cat ~/{.netrc,x}",
			"echo {a,b}",
			"echo {a,'b'}",
			"echo x{a,b}y",
			"echo 'unterminated {a,b}",
			"cat ~/.netr{c..c}",
			"echo 'x'{a,b}",
			`echo "a\"b"{c,d}`,
		} {
			got := classify(cmd)
			gomega.Expect(got.Form).NotTo(gomega.BeNil(), cmd)
			gomega.Expect(*got.Form).To(gomega.Equal("unverifiable"), cmd)
		}
	})

	ginkgo.It("leaves quoted braces alone", func() {
		for _, cmd := range []string{
			"gh -R bborbe/x pr view 1 --json a,b --jq '{a: .a, b: .b}'",
			`jq '{"a":1,"b":2}' f.json`,
			`echo "{a,b}"`,
			`echo \{a,b\}`,
			"echo {'a,b'}",
			`echo "$(echo "{a,b}")"`,
			"cat ${HOME}/x",
			"echo ${x:-{a,b}}",
		} {
			got := classify(cmd)
			if got.Form != nil {
				gomega.Expect(*got.Form).NotTo(gomega.Equal("unverifiable"), cmd)
			}
		}
	})
})

var _ = ginkgo.Describe("here-strings", func() {
	classify := func(cmd string) Verdict {
		return TierFor("Bash", map[string]any{"command": cmd}, loadAllowlist(), Context{})
	}

	ginkgo.It("keeps a genuine here-string unverifiable", func() {
		for _, cmd := range []string{
			"bash <<< 'git push --force'",
			"grep x <<< 'text'",
			`cat <<<"$x"`,
			"grep -cE x ./a<<<b.md",
		} {
			got := classify(cmd)
			gomega.Expect(got.Form).NotTo(gomega.BeNil(), cmd)
			gomega.Expect(*got.Form).To(gomega.Equal("unverifiable"), cmd)
		}
	})

	ginkgo.It("reads a quoted marker pattern as manager", func() {
		for _, cmd := range []string{
			"grep -cE '^(<<<<<<<|=======|>>>>>>>)' f.md",
			"grep -cE '<<<<<<<' f.md",
			"grep -cE '<<<' f.md",
			`grep -cE "<<" f.md`,
		} {
			gomega.Expect(classify(cmd).Tier).To(gomega.Equal("manager"), cmd)
		}
	})
})
