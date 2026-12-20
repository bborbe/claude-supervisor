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

// fleetStatusRegistry is a SessionRegistry whose Status can fail per session, so
// the unreadable-status skip is reachable from a test.
type fleetStatusRegistry struct {
	reloadRegistry
	statusErr map[string]error
}

func (f *fleetStatusRegistry) Status(ctx context.Context, id string) (*string, error) {
	if err := f.statusErr[id]; err != nil {
		return nil, err
	}
	return f.reloadRegistry.Status(ctx, id)
}

// outcomes maps a report onto session id → outcome, so a test can assert the
// whole vocabulary at once.
func outcomes(results []FleetCommandResult) map[string]FleetOutcome {
	byID := make(map[string]FleetOutcome, len(results))
	for _, result := range results {
		byID[result.SessionID] = result.Outcome
	}
	return byID
}

var _ = ginkgo.Describe("isAllowedSlashCommand", func() {
	ginkgo.DescribeTable("admits the fixed commands and every well-formed reconnect",
		func(command string) {
			gomega.Expect(isAllowedSlashCommand(command)).
				To(gomega.BeTrue(), "%q must be allowlisted", command)
		},
		ginkgo.Entry("compact", "/compact"),
		ginkgo.Entry("reload-plugins", "/reload-plugins"),
		ginkgo.Entry("a reconnect of the shared tts server", "/mcp reconnect tts"),
		ginkgo.Entry("a reconnect of a hyphenated server", "/mcp reconnect semantic-search"),
		ginkgo.Entry(
			"a reconnect of a doubly hyphenated server",
			"/mcp reconnect semantic-search-brogrammers",
		),
		ginkgo.Entry("a one-character name", "/mcp reconnect a"),
		ginkgo.Entry("a name starting with a digit", "/mcp reconnect 2fa"),
		ginkgo.Entry("effort low", "/effort low"),
		ginkgo.Entry("effort medium", "/effort medium"),
		ginkgo.Entry("effort high", "/effort high"),
		ginkgo.Entry("effort xhigh", "/effort xhigh"),
		ginkgo.Entry("effort max", "/effort max"),
		ginkgo.Entry("effort auto", "/effort auto"),
		ginkgo.Entry("a full model id", "/model claude-haiku-5-5"),
		ginkgo.Entry("a model alias", "/model opus"),
		ginkgo.Entry("a model id with a context suffix", "/model claude-fable-5-2[1m]"),
		ginkgo.Entry("a model name with a colon and a dot", "/model provider:model-4.1"),
		ginkgo.Entry("a router provider,model name", "/model deepseek,deepseek-v4-pro"),
		ginkgo.Entry("a provider/model name", "/model openrouter/some-model"),
		ginkgo.Entry("color red", "/color red"),
		ginkgo.Entry("color blue", "/color blue"),
		ginkgo.Entry("color green", "/color green"),
		ginkgo.Entry("color yellow", "/color yellow"),
		ginkgo.Entry("color purple", "/color purple"),
		ginkgo.Entry("color orange", "/color orange"),
		ginkgo.Entry("color pink", "/color pink"),
		ginkgo.Entry("color cyan", "/color cyan"),
		ginkgo.Entry("color default", "/color default"),
		ginkgo.Entry("rename a single word", "/rename my-session"),
		ginkgo.Entry("rename with internal spaces", "/rename Fix the Build"),
		ginkgo.Entry("rename with punctuation", "/rename Fix: build & test (2026-12-20)"),
	)

	// The argument is a bare name token, so the line written into a pane can only
	// ever be a reconnect of one configured server: no whitespace, no shell
	// metacharacter, no second word.
	ginkgo.DescribeTable("refuses every near miss",
		func(command string) {
			gomega.Expect(isAllowedSlashCommand(command)).
				To(gomega.BeFalse(), "%q must not be allowlisted", command)
		},
		ginkgo.Entry("no server", "/mcp reconnect"),
		ginkgo.Entry("a trailing space", "/mcp reconnect "),
		ginkgo.Entry("a leading space", " /mcp reconnect tts"),
		ginkgo.Entry("uppercase", "/mcp reconnect TTS"),
		ginkgo.Entry("an underscore", "/mcp reconnect semantic_search"),
		ginkgo.Entry("a path segment", "/mcp reconnect ../x"),
		ginkgo.Entry("a slash", "/mcp reconnect tts/x"),
		ginkgo.Entry("a second argument", "/mcp reconnect tts --force"),
		ginkgo.Entry("a shell separator", "/mcp reconnect tts; rm -rf /"),
		ginkgo.Entry("a trailing newline", "/mcp reconnect tts\necho pwned"),
		ginkgo.Entry("effort with no level", "/effort"),
		ginkgo.Entry("effort with a trailing space", "/effort "),
		ginkgo.Entry("an effort level the harness does not list", "/effort bogus"),
		ginkgo.Entry("an uppercase effort level", "/effort LOW"),
		ginkgo.Entry("effort with a second word", "/effort low extra"),
		ginkgo.Entry("effort with a trailing newline", "/effort low\n/exit"),
		ginkgo.Entry("model with no name", "/model"),
		ginkgo.Entry("model with a trailing space", "/model "),
		ginkgo.Entry("model with a second word", "/model a b"),
		ginkgo.Entry("model with a control character", "/model opus\x07"),
		ginkgo.Entry("model with a shell separator", "/model opus; rm -rf /"),
		ginkgo.Entry("model with a leading hyphen", "/model --help"),
		ginkgo.Entry("model with a trailing newline", "/model opus\n/exit"),
		ginkgo.Entry("model with a carriage return", "/model opus\r/exit"),
		ginkgo.Entry("model with an escape sequence", "/model opus\x1b[2J"),
		ginkgo.Entry("model with a double space", "/model  opus"),
		ginkgo.Entry("model with a tab separator", "/model\topus"),
		ginkgo.Entry("model with a leading space", " /model opus"),
		ginkgo.Entry("model with a non-ASCII name", "/model ópus"),
		ginkgo.Entry("model with a command substitution", "/model $(id)"),
		ginkgo.Entry("model with a backtick", "/model `id`"),
		// `@` opens the file-mention typeahead in a tab, which can eat the Enter.
		ginkgo.Entry("model with an at sign", "/model some-model@20261201"),
		ginkgo.Entry("effort with a double space", "/effort  low"),
		ginkgo.Entry("effort with a tab separator", "/effort\tlow"),
		ginkgo.Entry("color with no value", "/color"),
		ginkgo.Entry("color with a trailing space", "/color "),
		ginkgo.Entry("a colour the harness does not list", "/color bogus"),
		ginkgo.Entry("an uppercase colour", "/color RED"),
		ginkgo.Entry("color with a second word", "/color red extra"),
		ginkgo.Entry("color with a trailing newline", "/color red\n/exit"),
		ginkgo.Entry("color with a carriage return", "/color red\r/exit"),
		ginkgo.Entry("color with a control character", "/color red\x07"),
		ginkgo.Entry("color with an escape sequence", "/color red\x1b[2J"),
		ginkgo.Entry("color with a double space", "/color  red"),
		ginkgo.Entry("color with a tab separator", "/color\tred"),
		ginkgo.Entry("color with a leading space", " /color red"),
		ginkgo.Entry("rename with no name", "/rename"),
		ginkgo.Entry("rename with a trailing space", "/rename "),
		ginkgo.Entry("rename with a leading space", "/rename  Fix"),
		ginkgo.Entry("rename with a trailing space in the name", "/rename Fix "),
		ginkgo.Entry("rename with a trailing newline", "/rename Fix\nthe Build"),
		ginkgo.Entry("rename with a carriage return", "/rename Fix\r/exit"),
		ginkgo.Entry("rename with a control character", "/rename Fix\x07"),
		ginkgo.Entry("rename with an escape sequence", "/rename Fix\x1b[2J"),
		ginkgo.Entry("rename with a tab separator", "/rename\tFix"),
		ginkgo.Entry("rename with an at sign", "/rename Fix@home"),
		ginkgo.Entry("rename with an at sign mid-name", "/rename Fix @home"),
		ginkgo.Entry("clear", "/clear"),
		ginkgo.Entry("exit", "/exit"),
		ginkgo.Entry("an argument appended to a fixed command", "/compact now"),
		ginkgo.Entry("plain text", "hello"),
		ginkgo.Entry("empty", ""),
	)
})

var _ = ginkgo.Describe("RunFleetCommand", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("delivers to every idle session and reports delivered", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}, {PID: 11, SessionID: "s2"}},
			status:  map[string]*string{"s1": statusPtr("idle"), "s2": statusPtr("idle")},
		}
		slash := &reloadSlash{}
		report, err := RunFleetCommand(
			ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
			"/mcp reconnect tts", nil,
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetDelivered,
			"s2": FleetDelivered,
		}))
		gomega.Expect(slash.calls).To(gomega.Equal(map[string]int{"s1": 1, "s2": 1}))
		gomega.Expect(report.Command).To(gomega.Equal("/mcp reconnect tts"))
	})

	ginkgo.DescribeTable(
		"refuses a session setting when no sessions are named, delivering to nobody",
		func(command string, only []string) {
			registry := &reloadRegistry{
				entries: []RegistryEntry{{PID: 10, SessionID: "s1"}, {PID: 11, SessionID: "s2"}},
				status:  map[string]*string{"s1": statusPtr("idle"), "s2": statusPtr("idle")},
			}
			slash := &reloadSlash{}
			report, err := RunFleetCommand(
				ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
				command, only,
			)
			gomega.Expect(errors.Is(err, ErrSlashCommandNeedsSessions)).To(gomega.BeTrue())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("name the sessions"))
			gomega.Expect(report.Results).To(gomega.BeEmpty())
			gomega.Expect(slash.calls).To(gomega.BeEmpty())
		},
		ginkgo.Entry("effort, no list", "/effort high", nil),
		ginkgo.Entry("model, no list", "/model opus", nil),
		ginkgo.Entry("color, no list", "/color cyan", nil),
		ginkgo.Entry("rename, no list", "/rename New Name", nil),
		ginkgo.Entry("effort, an empty list", "/effort high", []string{}),
		ginkgo.Entry("color, an empty list", "/color cyan", []string{}),
		// liveSessions drops blank ids, so a list of them would otherwise widen to
		// every live session.
		ginkgo.Entry("effort, one empty id", "/effort high", []string{""}),
		ginkgo.Entry("model, one blank id", "/model opus", []string{" "}),
		ginkgo.Entry("rename, one blank id", "/rename New Name", []string{" "}),
	)

	ginkgo.DescribeTable(
		"delivers a session setting to the named session only",
		func(command string) {
			registry := &reloadRegistry{
				entries: []RegistryEntry{{PID: 10, SessionID: "s1"}, {PID: 11, SessionID: "s2"}},
				status:  map[string]*string{"s1": statusPtr("idle"), "s2": statusPtr("idle")},
			}
			slash := &reloadSlash{}
			report, err := RunFleetCommand(
				ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
				command, []string{"s2"},
			)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
				"s2": FleetDelivered,
			}))
			gomega.Expect(slash.calls).To(gomega.Equal(map[string]int{"s2": 1}))
		},
		ginkgo.Entry("effort", "/effort high"),
		ginkgo.Entry("model", "/model opus"),
		ginkgo.Entry("color", "/color cyan"),
		ginkgo.Entry("rename", "/rename New Name"),
	)

	ginkgo.It("skips a busy or waiting session without typing into it", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}, {PID: 11, SessionID: "s2"}},
			status:  map[string]*string{"s1": statusPtr("busy"), "s2": statusPtr("waiting")},
		}
		slash := &reloadSlash{}
		report, err := RunFleetCommand(
			ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
			"/mcp reconnect tts", nil,
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetBusy,
			"s2": FleetBusy,
		}))
		gomega.Expect(slash.calls).To(gomega.BeEmpty(), "a busy session must never be typed into")
	})

	ginkgo.It("reports no-pane for a shell", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("shell")},
		}
		slash := &reloadSlash{}
		report, err := RunFleetCommand(
			ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
			"/mcp reconnect tts", nil,
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetNoPane,
		}))
		gomega.Expect(slash.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("reports refused when the composer never became ready", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("idle")},
		}
		slash := &reloadSlash{errByID: map[string]error{
			"s1": errors.New("pane 7 showed no empty composer within 8s, so nothing was typed"),
		}}
		report, err := RunFleetCommand(
			ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
			"/mcp reconnect tts", nil,
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetRefused,
		}))
	})

	ginkgo.It("reports failed for an unclassifiable delivery error", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("idle")},
		}
		slash := &reloadSlash{errByID: map[string]error{"s1": errors.New("stdin write failed")}}
		report, err := RunFleetCommand(
			ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
			"/mcp reconnect tts", nil,
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetFailed,
		}))
	})

	ginkgo.It("reports failed when a session's status cannot be read", func() {
		registry := &fleetStatusRegistry{
			reloadRegistry: reloadRegistry{entries: []RegistryEntry{{PID: 10, SessionID: "s1"}}},
			statusErr:      map[string]error{"s1": errors.New("registry down")},
		}
		slash := &reloadSlash{}
		report, err := RunFleetCommand(
			ctx,
			ReloadFleetDeps{
				Registry: registry,
				Roster:   &reloadRoster{},
				Slash:    slash,
				Markers:  &reloadMarkers{},
			},
			"/mcp reconnect tts", nil,
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s1": FleetFailed,
		}))
		gomega.Expect(slash.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a command outside the allowlist without touching a session", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("idle")},
		}
		slash := &reloadSlash{}
		_, err := RunFleetCommand(
			ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
			"/clear", nil,
		)
		gomega.Expect(errors.Is(err, ErrSlashCommandNotAllowed)).To(gomega.BeTrue())
		gomega.Expect(slash.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("scopes the run to the named sessions", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}, {PID: 11, SessionID: "s2"}},
			status:  map[string]*string{"s1": statusPtr("idle"), "s2": statusPtr("idle")},
		}
		slash := &reloadSlash{}
		report, err := RunFleetCommand(
			ctx, reloadDeps(registry, &reloadRoster{}, slash, &reloadMarkers{}),
			"/mcp reconnect tts", []string{"s2"},
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(outcomes(report.Results)).To(gomega.Equal(map[string]FleetOutcome{
			"s2": FleetDelivered,
		}))
		gomega.Expect(slash.calls).To(gomega.Equal(map[string]int{"s2": 1}))
	})

	ginkgo.It("reports the population diff between the registry and the roster", func() {
		registry := &reloadRegistry{
			entries: []RegistryEntry{{PID: 10, SessionID: "s1"}},
			status:  map[string]*string{"s1": statusPtr("idle")},
		}
		roster := &reloadRoster{rows: []AgentRow{{SessionID: "s2"}}}
		report, err := RunFleetCommand(
			ctx, reloadDeps(registry, roster, &reloadSlash{}, &reloadMarkers{}),
			"/mcp reconnect tts", nil,
		)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(report.Missing).To(gomega.ConsistOf("s1"))
		gomega.Expect(report.Extra).To(gomega.ConsistOf("s2"))
	})
})
