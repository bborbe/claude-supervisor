// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from the former scripts/tests Python suite (this file pins the same contract).
//
// hooks/hooks.json carries the whole session-state contract — which Claude Code event
// means which state — and nothing else in the repo reads it. A swap of two arguments
// inverts every session's reported state and passes every other test in the suite.

const (
	hooksManifestPath = "../hooks/hooks.json"
	// The state hook now runs the Go subcommand, so the marker matches the SUBCOMMAND
	// NAME inside the args rather than a script path.
	hooksStateScript = "heartbeat-state"
)

// hooksExpected is the mapping this file exists to pin: a turn STARTING is `busy`, a
// turn ENDING is `idle`, a Notification passes the `notification` mode (the wrapper reads
// `notification_type` from the payload and records `waiting-on-operator` only for a real
// prompt — an idle reminder records nothing), and a finished session clears its own record
// so the directory does not grow forever.
var hooksExpected = map[string]string{
	"UserPromptSubmit": "busy",
	"Stop":             "idle",
	"Notification":     "notification",
	"SessionEnd":       "clear",
}

type hooksManifest struct {
	Hooks map[string][]hooksGroup `json:"hooks"`
}

type hooksGroup struct {
	Matcher string       `json:"matcher"`
	Hooks   []hooksEntry `json:"hooks"`
}

type hooksEntry struct {
	Type    string          `json:"type"`
	Command string          `json:"command"`
	Args    []string        `json:"args"`
	Timeout json.RawMessage `json:"timeout"`
}

func readHooksManifest() hooksManifest {
	body, err := os.ReadFile(hooksManifestPath)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var manifest hooksManifest
	gomega.Expect(json.Unmarshal(body, &manifest)).To(gomega.Succeed())
	return manifest
}

// hooksStateArgFor returns the state argument the manifest passes for an event, or ""
// when it passes none.
func hooksStateArgFor(manifest hooksManifest, event string) string {
	for _, group := range manifest.Hooks[event] {
		for _, hook := range group.Hooks {
			found := false
			for _, arg := range hook.Args {
				if strings.Contains(arg, hooksStateScript) {
					found = true
				}
			}
			if found && len(hook.Args) > 0 {
				return hook.Args[len(hook.Args)-1]
			}
		}
	}
	return ""
}

var _ = ginkgo.Describe("hooks/hooks.json manifest contract", func() {
	var manifest hooksManifest

	ginkgo.BeforeEach(func() {
		manifest = readHooksManifest()
		gomega.Expect(manifest.Hooks).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("maps every state event to its intended state", func() {
		for event, expected := range hooksExpected {
			gomega.Expect(hooksStateArgFor(manifest, event)).To(gomega.Equal(expected),
				"%s must record %q — a swap here inverts every session's state", event, expected)
		}
	})

	ginkgo.It("wires no other event to a state record", func() {
		for event := range manifest.Hooks {
			if _, ok := hooksExpected[event]; ok {
				continue
			}
			gomega.Expect(hooksStateArgFor(manifest, event)).To(gomega.BeEmpty(),
				"%s must not write a state record", event)
		}
	})

	ginkgo.It("runs the state hook as the claude-wrapper subcommand", func() {
		for event := range hooksExpected {
			for _, group := range manifest.Hooks[event] {
				for _, hook := range group.Hooks {
					if hooksStateArgFor(manifest, event) == "" {
						continue
					}
					named := false
					for _, arg := range hook.Args {
						if strings.Contains(arg, hooksStateScript) {
							named = true
						}
					}
					if !named {
						continue
					}
					gomega.Expect(hook.Command).To(gomega.Equal("claude-wrapper"),
						"%s must run the wrapper, got: %s", event, hook.Command)
					gomega.Expect(hook.Args).NotTo(gomega.BeEmpty(), "%s names no args", event)
					gomega.Expect(hook.Args[0]).To(gomega.Equal(hooksStateScript),
						"%s must name the %s subcommand first, got: %v", event, hooksStateScript, hook.Args)
				}
			}
		}
	})

	ginkgo.It("gives every state hook a bounded numeric timeout", func() {
		for event := range hooksExpected {
			for _, group := range manifest.Hooks[event] {
				for _, hook := range group.Hooks {
					named := false
					for _, arg := range hook.Args {
						if strings.Contains(arg, hooksStateScript) {
							named = true
						}
					}
					if !named {
						continue
					}
					gomega.Expect(len(hook.Timeout)).NotTo(gomega.BeZero(), "%s has no timeout", event)
					var timeout any
					gomega.Expect(json.Unmarshal(hook.Timeout, &timeout)).To(gomega.Succeed())
					seconds, ok := timeout.(float64)
					gomega.Expect(ok).To(gomega.BeTrue(), "%s's timeout is not a number", event)
					gomega.Expect(seconds).To(gomega.BeNumerically("<=", 30),
						"%s's timeout is too long", event)
				}
			}
		}
	})

	ginkgo.It("runs the Go permission-answer hook and not a python poller", func() {
		groups := manifest.Hooks["PermissionRequest"]
		gomega.Expect(groups).To(gomega.HaveLen(2),
			"expected exactly two PermissionRequest groups (unscoped permission hook + AskUserQuestion menu hook), got %d: %v",
			len(groups), groups)
		var permissionCommand, menuCommand string
		var permissionMatcher, menuMatcher string
		for _, group := range groups {
			for _, hook := range group.Hooks {
				if strings.Contains(hook.Command, "attention-controller-permission-answer-hook") {
					permissionCommand = hook.Command
					permissionMatcher = group.Matcher
				}
				if strings.Contains(hook.Command, "attention-controller-menu-answer-hook") {
					menuCommand = hook.Command
					menuMatcher = group.Matcher
				}
			}
		}
		gomega.Expect(permissionCommand).NotTo(gomega.BeEmpty(),
			"expected a PermissionRequest command running the permission-answer hook, got %v", groups)
		gomega.Expect(permissionMatcher).To(gomega.BeEmpty(),
			"the permission-answer hook must stay unscoped, got matcher %q", permissionMatcher)
		gomega.Expect(permissionCommand).NotTo(gomega.ContainSubstring("python3"),
			"the permission relay must not be a python poll: %s", permissionCommand)
		gomega.Expect(permissionCommand).NotTo(gomega.ContainSubstring(".py"),
			"the permission relay must not name a script: %s", permissionCommand)
		gomega.Expect(permissionCommand).To(gomega.ContainSubstring("exit 0"),
			"the permission relay must fail open when the binary is absent: %s", permissionCommand)
		gomega.Expect(menuCommand).NotTo(gomega.BeEmpty(),
			"expected a PermissionRequest command running the menu-answer hook, got %v", groups)
		gomega.Expect(menuMatcher).To(gomega.Equal("AskUserQuestion"),
			"the menu-answer hook must be scoped to AskUserQuestion, got %q", menuMatcher)
		gomega.Expect(menuCommand).NotTo(gomega.ContainSubstring("python3"))
		gomega.Expect(menuCommand).NotTo(gomega.ContainSubstring(".py"))
		gomega.Expect(menuCommand).To(gomega.ContainSubstring("exit 0"),
			"the menu hook must fail open when the binary is absent or exits non-zero: %s", menuCommand)
	})

	ginkgo.It("runs the answer-drain hook as the unscoped SessionStart group", func() {
		groups := manifest.Hooks["SessionStart"]
		gomega.Expect(groups).To(gomega.HaveLen(1),
			"expected exactly one SessionStart hook group, got %d", len(groups))
		gomega.Expect(groups[0].Matcher).To(gomega.BeEmpty(),
			"the SessionStart drain is unscoped — it runs for every start and resume")
		gomega.Expect(groups[0].Hooks).To(gomega.HaveLen(1),
			"expected exactly one SessionStart hook entry, got %d", len(groups[0].Hooks))
		hook := groups[0].Hooks[0]
		gomega.Expect(hook.Command).To(gomega.Equal("claude-wrapper"),
			"the answer drain runs the claude-wrapper subcommand, got %q", hook.Command)
		gomega.Expect(hook.Args).To(gomega.Equal([]string{"answer-drain"}),
			"the SessionStart hook must run `claude-wrapper answer-drain`, got %v", hook.Args)
	})

	ginkgo.It("runs the answer-pointer hook as an unscoped Stop group", func() {
		groups := manifest.Hooks["Stop"]
		found := false
		for _, group := range groups {
			gomega.Expect(group.Matcher).To(gomega.BeEmpty(),
				"every Stop hook group is unscoped — it runs for every turn end")
			for _, hook := range group.Hooks {
				if len(hook.Args) == 0 || hook.Args[0] != "answer-pointer" {
					continue
				}
				found = true
				gomega.Expect(hook.Command).To(gomega.Equal("claude-wrapper"),
					"the answer pointer runs the claude-wrapper subcommand, got %q", hook.Command)
				gomega.Expect(hook.Args).To(gomega.Equal([]string{"answer-pointer"}),
					"the Stop hook must run `claude-wrapper answer-pointer`, got %v", hook.Args)
				var timeout any
				gomega.Expect(json.Unmarshal(hook.Timeout, &timeout)).To(gomega.Succeed())
				seconds, ok := timeout.(float64)
				gomega.Expect(ok).To(gomega.BeTrue(), "the answer-pointer timeout is not a number")
				gomega.Expect(seconds).To(gomega.BeNumerically(">", 0))
				gomega.Expect(seconds).To(gomega.BeNumerically("<=", 30),
					"the answer-pointer timeout is too long")
			}
		}
		gomega.Expect(found).To(gomega.BeTrue(),
			"expected a Stop hook group running `claude-wrapper answer-pointer`, got %v", groups)
	})
})
