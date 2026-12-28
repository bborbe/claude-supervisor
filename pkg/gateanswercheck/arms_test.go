// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck_test

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/gateanswercheck"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

var _ = ginkgo.Describe("the permission path", func() {
	base := func() gateanswercheck.PermissionInput {
		return gateanswercheck.PermissionInput{
			Item: map[string]any{
				"payload": "Bash: git status", "created_at": "2026-12-17T08:00:00Z",
			},
			Question: map[string]any{
				"kind": "permission", "tool_name": "Bash",
				"input":        map[string]any{"command": "git status"},
				"requested_at": "2026-12-17T08:00:01Z",
			},
			Why:       "spawned by this session",
			MaxTier:   "operator",
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
			Producer:  "11111111-1111-4111-8111-111111111111",
		}
	}

	ginkgo.DescribeTable("refuses what it cannot judge",
		func(mutate func(*gateanswercheck.PermissionInput), wantVerdict, wantWhy string) {
			in := base()
			mutate(&in)
			out := gateanswercheck.DecidePermission(in)
			gomega.Expect(out["verdict"]).To(gomega.Equal(wantVerdict))
			gomega.Expect(out["why"]).To(gomega.Equal(wantWhy))
		},
		ginkgo.Entry("a park that is not a permission",
			func(in *gateanswercheck.PermissionInput) { in.Question["kind"] = "question" },
			gateanswercheck.Escalate, "wrapper park is a question, not a permission"),
		ginkgo.Entry("a typeless park",
			func(in *gateanswercheck.PermissionInput) { delete(in.Question, "kind") },
			gateanswercheck.Escalate, "wrapper park is a typeless, not a permission"),
		ginkgo.Entry("a tool a manager may not settle",
			func(in *gateanswercheck.PermissionInput) { in.Question["tool_name"] = "mcp__jira__search" },
			gateanswercheck.Escalate, "tool not unattended-answerable: mcp__jira__search"),
		ginkgo.Entry("a card naming a different tool than the park",
			func(in *gateanswercheck.PermissionInput) { in.Item["payload"] = "Write: /tmp/x" },
			gateanswercheck.Escalate, "card names tool Write but the park is Bash"),
		ginkgo.Entry("a Bash command that runs a script file",
			func(in *gateanswercheck.PermissionInput) {
				in.Question["input"] = map[string]any{"command": "bash ./deploy.sh"}
			},
			gateanswercheck.Escalate, "Bash runs a script file — unseen code"),
		ginkgo.Entry("an unreadable brief",
			func(in *gateanswercheck.PermissionInput) { in.TaskFiles = nil },
			gateanswercheck.Escalate, "brief unreadable: vault pages could not be walked"),
		ginkgo.Entry("two vault pages stamping the producer",
			func(in *gateanswercheck.PermissionInput) {
				in.TaskFiles = []string{"/vault/25 Tasks/A.md", "/vault/25 Tasks/B.md"}
			},
			gateanswercheck.Escalate, "brief unreadable: 2 vault pages stamp 11111111"),
	)

	ginkgo.It("answers a manager-tier Bash card, naming the tier's reason", func() {
		out := gateanswercheck.DecidePermission(base())
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
		gomega.Expect(out["tier"]).To(gomega.Equal("manager"))
		gomega.Expect(out["task_file"]).To(gomega.Equal("/vault/25 Tasks/T.md"))
		gomega.Expect(out["expect"]).NotTo(gomega.BeNil())
	})

	ginkgo.It("refuses a re-check whose expect hash no longer matches", func() {
		in := base()
		in.Answering = true
		in.Expect = "stale"
		out := gateanswercheck.DecidePermission(in)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Skip))
		gomega.Expect(out["why"]).To(gomega.Equal("expect mismatch: the parked call changed since it was judged"))
	})
})

var _ = ginkgo.Describe("the write target and the last gates", func() {
	ginkgo.It("refuses a write outside the worker's cwd and /tmp", func() {
		why := gateanswercheck.WriteTargetRefusal("Write",
			map[string]any{"file_path": "/etc/passwd"}, "/Users/x/work")
		gomega.Expect(why).To(gomega.Equal("write target /etc/passwd is outside the worker's cwd and /tmp"))
	})

	ginkgo.It("refuses a write into ~/.claude for everyone", func() {
		home, err := os.UserHomeDir()
		gomega.Expect(err).To(gomega.BeNil())
		why := gateanswercheck.WriteTargetRefusal("Edit",
			map[string]any{"file_path": filepath.Join(home, ".claude", "settings.json")}, home)
		gomega.Expect(why).To(gomega.Equal("write into ~/.claude is operator-only"))
	})

	ginkgo.It("allows a write inside the worker's cwd", func() {
		gomega.Expect(gateanswercheck.WriteTargetRefusal("Write",
			map[string]any{"file_path": "/Users/x/work/a.go"}, "/Users/x/work")).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a card whose command is not the park's", func() {
		why := gateanswercheck.CommandMismatch("Bash",
			map[string]any{"command": "go test ./..."},
			map[string]any{"command": "git ls-remote origin"}, "Bash: go test ./...")
		gomega.Expect(why).To(gomega.Equal(
			`card shows "go test ./..." but the park asks "git ls-remote origin" — refusing an answer for a different call`))
	})

	ginkgo.It("refuses a truncated payload rather than guessing", func() {
		why := gateanswercheck.CommandMismatch("Bash",
			map[string]any{"command": "a"}, map[string]any{"command": "b"},
			strings.Repeat("x", gateanswercheck.CardPayloadCap))
		gomega.Expect(why).To(gomega.Equal(
			"card payload truncated at 2000 runes — cannot verify it names this park's command"))
	})

	// A payload cut at the store's cap shows a prefix of the parked command; the
	// difference is the cut, not a different gate.
	ginkgo.It("accepts a capped payload that is a prefix of the parked command", func() {
		command := strings.Repeat("a", gateanswercheck.CardPayloadCap)
		payload := "Bash: " + command
		why := gateanswercheck.CommandMismatch("Bash",
			map[string]any{"command": command},
			map[string]any{"command": command + " --tail"},
			payload)
		gomega.Expect(why).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses a capped payload that is not a prefix of the parked command", func() {
		payload := "Bash: " + strings.Repeat("x", gateanswercheck.CardPayloadCap)
		why := gateanswercheck.CommandMismatch("Bash",
			map[string]any{"command": strings.Repeat("x", gateanswercheck.CardPayloadCap)},
			map[string]any{"command": "git status"},
			payload)
		gomega.Expect(why).To(gomega.Equal(
			"card payload truncated at 2000 runes — cannot verify it names this park's command"))
	})

	ginkgo.It("refuses a card bound to a different gate", func() {
		gomega.Expect(gateanswercheck.RequestIDMismatch("req-a", "req-b")).To(gomega.Equal(
			"card names gate req-a but the park is req-b — refusing an answer for a different call"))
		gomega.Expect(gateanswercheck.RequestIDMismatch("", "req-b")).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("the pick branch", func() {
	pick := func(mutate func(map[string]any)) map[string]any {
		item := map[string]any{
			"interrupt_class": "pick",
			"producer_kind":   "session",
			"payload":         "pick — 1. split the helper (recommended) · 2. leave it",
			"options": []any{
				map[string]any{"label": "split the helper", "recommended": true},
				map[string]any{"label": "leave it"},
			},
		}
		if mutate != nil {
			mutate(item)
		}
		return item
	}

	ginkgo.DescribeTable("refuses a card that is not a pick this path may take",
		func(mutate func(map[string]any), want string) {
			gomega.Expect(gateanswercheck.PickShapeRefusal(pick(mutate))).To(gomega.Equal(want))
		},
		ginkgo.Entry("an unclassed message card",
			func(m map[string]any) { delete(m, "interrupt_class") }, "message card is unclassed, not a pick"),
		ginkgo.Entry("a pick raised by something that is not a session",
			func(m map[string]any) { m["producer_kind"] = "cron" }, "pick raised by cron, not a worker session"),
		ginkgo.Entry("a hook modal menu",
			func(m map[string]any) { m["provenance_class"] = "hook" },
			"a hook menu (modal) card — answered by keystroke, not by this path"),
		ginkgo.Entry("a card carrying questions",
			func(m map[string]any) { m["questions"] = []any{map[string]any{"q": "x"}} },
			"a hook menu (modal) card — answered by keystroke, not by this path"),
	)

	ginkgo.It("answers a plain pick and names the recommended label", func() {
		out := gateanswercheck.DecidePick(pick(nil), "11111111-1111-4111-8111-111111111111",
			"spawned by this session", []string{"/vault/25 Tasks/T.md"})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
		gomega.Expect(out["recommended"]).To(gomega.Equal("split the helper"))
	})

	ginkgo.It("escalates a pick whose label offers an operator-only action", func() {
		out := gateanswercheck.DecidePick(pick(func(m map[string]any) {
			m["options"] = []any{
				map[string]any{"label": "push to origin", "recommended": true},
				map[string]any{"label": "leave it"},
			}
		}), "11111111-1111-4111-8111-111111111111", "spawned by this session",
			[]string{"/vault/25 Tasks/T.md"})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(out["why"]).To(gomega.Equal("pick offers an operator-only action: outbound"))
	})

	ginkgo.It("does not escalate a payload that merely mentions an outbound word", func() {
		// The split that matters: `push` in prose is answerable, `push` as an option is not.
		out := gateanswercheck.DecidePick(pick(func(m map[string]any) {
			m["payload"] = "pick — the worker already pushed its branch; 1. continue 2. stop"
			m["options"] = []any{
				map[string]any{"label": "continue", "recommended": true},
				map[string]any{"label": "stop"},
			}
		}), "11111111-1111-4111-8111-111111111111", "spawned by this session",
			[]string{"/vault/25 Tasks/T.md"})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
	})

	ginkgo.It("escalates a pick with no single recommended option", func() {
		out := gateanswercheck.DecidePick(pick(func(m map[string]any) {
			m["options"] = []any{
				map[string]any{"label": "a", "recommended": true},
				map[string]any{"label": "b", "recommended": true},
			}
		}), "11111111-1111-4111-8111-111111111111", "spawned by this session",
			[]string{"/vault/25 Tasks/T.md"})
		gomega.Expect(out["why"]).To(gomega.Equal("no single recommended option"))
	})
	ginkgo.It("escalates every operator-only pick class, including snake_case and tabs", func() {
		for _, tc := range []struct{ text, cls string }{
			{"deploy it to prod", "prod/deploy"}, {"merge the PR", "merge/release"},
			{"delete the branch", "delete"}, {"rm\t-rf /tmp/x", "delete"},
			{"force push the fix", "force-push"}, {"force_push the fix", "force-push"},
			{"rotate the API key", "secrets"}, {"rotate the api_key", "secrets"},
			{"close the live trade", "live-trade"}, {"ack the TDR", "tdr"},
			{"approve the plan", "approve"}, {"kubectl scale it", "runtime"},
			{"launchctl kickstart", "runtime"},
		} {
			out := gateanswercheck.DecidePick(pick(func(m map[string]any) {
				m["payload"] = "pick — 1. " + tc.text + " (recommended)"
			}), "11111111-1111-4111-8111-111111111111", "spawned by this session",
				[]string{"/vault/25 Tasks/T.md"})
			gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate), tc.text)
			gomega.Expect(out["why"]).To(gomega.ContainSubstring(tc.cls), tc.text)
		}
	})
})

var _ = ginkgo.Describe("the approve branch", func() {
	card := func(mutate func(map[string]any)) map[string]any {
		item := map[string]any{
			"answer_mechanism": "message",
			"interrupt_class":  "approve",
			"dedup_key":        "command-approval:abc",
			"target":           "goal:My Goal",
			"payload":          "Run:\n```\ngit status\n```\ncwd: `/work`\n",
			"options":          []any{map[string]any{"label": "run it", "recommended": true}, map[string]any{"label": "no"}},
		}
		if mutate != nil {
			mutate(item)
		}
		return item
	}
	in := func(item map[string]any) gateanswercheck.ApproveInput {
		return gateanswercheck.ApproveInput{
			Item: item, GoalTitles: []string{"My Goal"}, MaxTier: "operator",
			Why: "spawned by this session", Producer: "11111111-1111-4111-8111-111111111111",
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
		}
	}

	ginkgo.It("recognises an approve card only by its command-approval key", func() {
		gomega.Expect(gateanswercheck.IsApproveCard(card(nil))).To(gomega.BeTrue())
		gomega.Expect(gateanswercheck.IsApproveCard(card(func(m map[string]any) { m["dedup_key"] = "other" }))).
			To(gomega.BeFalse(), "interrupt_class alone is self-report")
	})

	ginkgo.It("extracts the fenced command and excludes the cwd line", func() {
		command, cwd, ok := gateanswercheck.ApproveCommand("Run:\n```bash\ngit status\n```\ncwd: `/work`\n")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(command).To(gomega.Equal("git status"))
		gomega.Expect(cwd).To(gomega.Equal("/work"))
	})

	ginkgo.It("refuses a payload with no fenced command", func() {
		_, _, ok := gateanswercheck.ApproveCommand("no fence here")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("answers a manager-tier approve card for its own subject", func() {
		out := gateanswercheck.DecideApprove(in(card(nil)))
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
		gomega.Expect(out["tier"]).To(gomega.Equal("manager"))
		gomega.Expect(out["recommended"]).To(gomega.Equal("run it"))
	})

	ginkgo.It("escalates a card targeted at another subject", func() {
		out := gateanswercheck.DecideApprove(in(card(func(m map[string]any) { m["target"] = "goal:Someone Else" })))
		gomega.Expect(out["why"]).To(gomega.Equal("target 'goal:Someone Else' is not this manager's subject"))
	})

	ginkgo.It("escalates a fleet-targeted card, which no manager owns", func() {
		out := gateanswercheck.DecideApprove(in(card(func(m map[string]any) { m["target"] = "fleet" })))
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
	})

	ginkgo.It("escalates a command that runs a script file", func() {
		out := gateanswercheck.DecideApprove(in(card(func(m map[string]any) {
			m["payload"] = "Run:\n```\nbash ./deploy.sh\n```\n"
		})))
		gomega.Expect(out["why"]).To(gomega.Equal("Bash runs a script file — unseen code"))
	})

	ginkgo.It("refuses when this manager has no subject at all", func() {
		input := in(card(nil))
		input.GoalTitles = nil
		out := gateanswercheck.DecideApprove(input)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
	})
})

var _ = ginkgo.Describe("the ownership decision", func() {
	base := func() gateanswercheck.OwnershipInput {
		return gateanswercheck.OwnershipInput{
			SelfID:    "11111111-1111-4111-8111-111111111111",
			Producer:  "22222222-2222-4222-8222-222222222222",
			SpawnEdge: func(_, _ string) (bool, string) { return true, "spawned by this session" },
		}
	}

	ginkgo.DescribeTable("refuses what it may not answer for",
		func(mutate func(*gateanswercheck.OwnershipInput), wantWhy string) {
			in := base()
			mutate(&in)
			owned, why := gateanswercheck.DecideOwnership(in)
			gomega.Expect(owned).To(gomega.BeFalse())
			gomega.Expect(why).To(gomega.Equal(wantWhy))
		},
		ginkgo.Entry("a card naming no producer",
			func(in *gateanswercheck.OwnershipInput) { in.Producer = "" },
			"card names no producing session"),
		ginkgo.Entry("the operator's own workspace",
			func(in *gateanswercheck.OwnershipInput) { in.RoleHuman = true },
			"role: human — the operator's own workspace, never a manager's"),
		ginkgo.Entry("a session under an operator hold",
			func(in *gateanswercheck.OwnershipInput) { in.Holds = []string{in.Producer} },
			"session carries an operator hold"),
		ginkgo.Entry("no spawn-edge probe at all",
			func(in *gateanswercheck.OwnershipInput) { in.SpawnEdge = nil },
			"spawn-edge probe unavailable — ownership cannot be established"),
		ginkgo.Entry("a session another manager spawned",
			func(in *gateanswercheck.OwnershipInput) {
				in.SpawnEdge = func(_, _ string) (bool, string) { return false, "" }
			},
			"not spawned by this session (22222222-2222-4222-8222-222222222222)"),
	)

	ginkgo.It("accepts a session it spawned", func() {
		owned, why := gateanswercheck.DecideOwnership(base())
		gomega.Expect(owned).To(gomega.BeTrue())
		gomega.Expect(why).To(gomega.Equal("spawned by this session"))
	})

	ginkgo.It("accepts a session it adopted by claim, without a spawn edge", func() {
		in := base()
		in.SpawnEdge = nil
		in.Claims = map[string]string{in.Producer: in.SelfID}
		owned, why := gateanswercheck.DecideOwnership(in)
		gomega.Expect(owned).To(gomega.BeTrue())
		gomega.Expect(why).To(gomega.Equal("adopted by this session (ownership claim)"))
	})
})

var _ = ginkgo.Describe("Decide", func() {
	const self = "11111111-1111-4111-8111-111111111111"
	const producer = "22222222-2222-4222-8222-222222222222"
	base := func() gateanswercheck.DecideInput {
		return gateanswercheck.DecideInput{
			ItemID: "item-1", SelfID: self, Holds: map[string]bool{},
			Claims: map[string]string{}, Allowlist: []permissiontier.AllowlistEntry{},
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
			SpawnEdge: func(_, _ string) (bool, string) { return true, "spawned by this session" },
			MaxTier:   "operator",
		}
	}
	ginkgo.It("answers a plain pick", func() {
		in := base()
		in.Item = map[string]any{
			"state": "open", "answer_mechanism": "message", "interrupt_class": "pick",
			"producer_kind": "session", "producer_id": producer,
			"payload": "pick — 1. split (recommended) · 2. leave",
			"options": []any{
				map[string]any{"label": "split", "recommended": true},
				map[string]any{"label": "leave"},
			},
		}
		out := gateanswercheck.Decide(in)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
		gomega.Expect(out["kind"]).To(gomega.Equal("pick"))
		gomega.Expect(out["recommended"]).To(gomega.Equal("split"))
	})
	ginkgo.It("answers a permission card", func() {
		in := base()
		in.Item = map[string]any{
			"state": "open", "answer_mechanism": "permission", "producer_id": producer,
			"payload":    "Bash: git status",
			"created_at": "2026-12-17T08:00:00Z",
		}
		in.Sessions = []map[string]any{{
			"id": producer, "cwd": "/work",
			"question": map[string]any{
				"kind": "permission", "tool_name": "Bash", "request_id": "req-1",
				"requested_at": "2026-12-17T08:00:01Z",
				"input":        map[string]any{"command": "git status"},
			},
		}}
		out := gateanswercheck.Decide(in)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
		gomega.Expect(out["kind"]).To(gomega.Equal("permission"))
		gomega.Expect(out["tier"]).To(gomega.Equal("manager"))
	})
	ginkgo.It("answers a question card under the pick rules", func() {
		in := base()
		in.Item = map[string]any{
			"state": "open", "answer_mechanism": "permission", "producer_id": producer,
			"payload":    "AskUserQuestion: pick one",
			"created_at": "2026-12-17T08:00:00Z",
		}
		in.Sessions = []map[string]any{{
			"id": producer,
			"question": map[string]any{
				"kind": "question", "request_id": "req-q",
				"requested_at": "2026-12-17T08:00:01Z",
				"input": map[string]any{"questions": []any{map[string]any{
					"question": "Which approach?",
					"options": []any{
						map[string]any{"label": "split", "recommended": true},
						map[string]any{"label": "leave"},
					},
				}}},
			},
		}}
		out := gateanswercheck.Decide(in)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
		gomega.Expect(out["kind"]).To(gomega.Equal("question"))
		gomega.Expect(out["recommended"]).To(gomega.Equal("split"))
	})
	ginkgo.It("builds the answer argv for each kind", func() {
		gomega.Expect(gateanswercheck.AnswerArgv(map[string]any{
			"item_id": "i", "verdict": gateanswercheck.Answerable, "kind": "permission",
		}, "")).To(gomega.Equal([]string{
			"claude-wrapper", "attention-answer", "answer", "i", "--by", "supervisor:gate-answerer", "--decision", "allow",
		}))
	})
})

var _ = ginkgo.Describe("the decision-arm review fixes", func() {
	ginkgo.It("escalates a multi-select question even when multiSelect is a truthy non-bool", func() {
		const self = "11111111-1111-4111-8111-111111111111"
		const producer = "22222222-2222-4222-8222-222222222222"
		for _, multi := range []any{true, "yes", 1} {
			out := gateanswercheck.Decide(gateanswercheck.DecideInput{
				ItemID: "item-1", SelfID: self, Holds: map[string]bool{}, Claims: map[string]string{},
				Allowlist: []permissiontier.AllowlistEntry{},
				TaskFiles: []string{"/vault/25 Tasks/T.md"},
				SpawnEdge: func(_, _ string) (bool, string) { return true, "spawned by this session" },
				MaxTier:   "operator",
				Item: map[string]any{
					"state": "open", "answer_mechanism": "permission", "producer_id": producer,
					"payload": "AskUserQuestion: pick", "created_at": "2026-12-17T08:00:00Z",
				},
				Sessions: []map[string]any{{
					"id": producer,
					"question": map[string]any{
						"kind": "question", "request_id": "req-q",
						"requested_at": "2026-12-17T08:00:01Z",
						"input": map[string]any{"questions": []any{map[string]any{
							"question": "Which approach?", "multiSelect": multi,
							"options": []any{
								map[string]any{"label": "split", "recommended": true},
								map[string]any{"label": "leave"},
							},
						}}},
					},
				}},
			})
			gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate), "%v", multi)
			gomega.Expect(out["why"]).To(gomega.Equal("multi-select question — no single answer"))
		}
	})

	ginkgo.It("escalates git push -f under the force-push class", func() {
		out := gateanswercheck.DecidePick(map[string]any{
			"interrupt_class": "pick", "producer_kind": "session",
			"payload": "pick — 1. git push -f origin main (recommended) · 2. leave",
			"options": []any{
				map[string]any{"label": "git push -f origin main", "recommended": true},
				map[string]any{"label": "leave"},
			},
		}, "11111111-1111-4111-8111-111111111111", "spawned by this session",
			[]string{"/vault/25 Tasks/T.md"})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(out["why"]).To(gomega.ContainSubstring("force-push"))
	})

	ginkgo.It("truncates a producer prefix on rune boundaries", func() {
		out := gateanswercheck.DecidePick(map[string]any{
			"interrupt_class": "pick", "producer_kind": "session",
			"payload": "pick — 1. split (recommended) · 2. leave",
			"options": []any{
				map[string]any{"label": "split", "recommended": true},
				map[string]any{"label": "leave"},
			},
		}, "éééééééééé", "spawned by this session",
			[]string{"/vault/25 Tasks/A.md", "/vault/25 Tasks/B.md"})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(out["why"]).To(gomega.Equal("brief unreadable: 2 vault pages stamp éééééééé"))
	})

	ginkgo.It("matches Python's command_text for non-string Bash commands and non-dict input", func() {
		in := gateanswercheck.PermissionInput{
			Item: map[string]any{
				"payload": "Bash: 42", "created_at": "2026-12-17T08:00:00Z",
			},
			Question: map[string]any{
				"kind": "permission", "tool_name": "Bash",
				"input":        map[string]any{"command": 42},
				"requested_at": "2026-12-17T08:00:01Z",
			},
			Why: "spawned", MaxTier: "operator", TaskFiles: []string{"/vault/25 Tasks/T.md"},
			Producer: "11111111-1111-4111-8111-111111111111",
		}
		out := gateanswercheck.DecidePermission(in)
		gomega.Expect(out["command"]).To(gomega.Equal("42"))
	})

	ginkgo.It("records a non-string file_path as its string form and ignores an empty one", func() {
		in := gateanswercheck.PermissionInput{
			Item: map[string]any{
				"payload": "Read: 42", "created_at": "2026-12-17T08:00:00Z",
			},
			Question: map[string]any{
				"kind": "permission", "tool_name": "Read",
				"input":        map[string]any{"file_path": 42},
				"requested_at": "2026-12-17T08:00:01Z",
			},
			Why: "spawned", MaxTier: "operator", TaskFiles: []string{"/vault/25 Tasks/T.md"},
			Producer: "11111111-1111-4111-8111-111111111111",
		}
		out := gateanswercheck.DecidePermission(in)
		gomega.Expect(out["file_path"]).To(gomega.Equal("42"))
		in.Question["input"] = map[string]any{"file_path": ""}
		out = gateanswercheck.DecidePermission(in)
		gomega.Expect(out["file_path"]).To(gomega.BeNil())
	})

	ginkgo.It("refuses a non-string request_id bound to a different gate", func() {
		in := gateanswercheck.PermissionInput{
			Item: map[string]any{
				"payload": "Bash: git status", "created_at": "2026-12-17T08:00:00Z",
				"request_id": 123,
			},
			Question: map[string]any{
				"kind": "permission", "tool_name": "Bash",
				"input":        map[string]any{"command": "git status"},
				"request_id":   "req-b",
				"requested_at": "2026-12-17T08:00:01Z",
			},
			Why: "spawned", MaxTier: "operator", TaskFiles: []string{"/vault/25 Tasks/T.md"},
			Producer: "11111111-1111-4111-8111-111111111111",
		}
		out := gateanswercheck.DecidePermission(in)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(out["why"]).To(gomega.ContainSubstring("card names gate 123"))
	})

	ginkgo.It("escalates an approve card whose command is operator-tier", func() {
		card := map[string]any{
			"answer_mechanism": "message", "interrupt_class": "approve",
			"dedup_key": "command-approval:abc", "target": "goal:My Goal",
			"payload": "Run:\n```\ngit push --force origin main\n```\n",
			"options": []any{map[string]any{"label": "run it", "recommended": true}, map[string]any{"label": "no"}},
		}
		out := gateanswercheck.DecideApprove(gateanswercheck.ApproveInput{
			Item: card, GoalTitles: []string{"My Goal"}, MaxTier: "operator",
			Why: "spawned by this session", Producer: "11111111-1111-4111-8111-111111111111",
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
		})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(out["why"]).To(gomega.ContainSubstring("operator tier"))
	})

	ginkgo.It("skips an approve card whose tier is above the caller's ceiling", func() {
		card := map[string]any{
			"answer_mechanism": "message", "interrupt_class": "approve",
			"dedup_key": "command-approval:abc", "target": "goal:My Goal",
			"payload": "Run:\n```\ngit status\n```\n",
			"options": []any{map[string]any{"label": "run it", "recommended": true}, map[string]any{"label": "no"}},
		}
		out := gateanswercheck.DecideApprove(gateanswercheck.ApproveInput{
			Item: card, GoalTitles: []string{"My Goal"}, MaxTier: "mechanical",
			Why: "spawned by this session", Producer: "11111111-1111-4111-8111-111111111111",
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
		})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Skip))
	})

	ginkgo.It("escalates an approve card with no single recommended option", func() {
		card := map[string]any{
			"answer_mechanism": "message", "interrupt_class": "approve",
			"dedup_key": "command-approval:abc", "target": "goal:My Goal",
			"payload": "Run:\n```\ngit status\n```\n",
			"options": []any{map[string]any{"label": "run it"}, map[string]any{"label": "no"}},
		}
		out := gateanswercheck.DecideApprove(gateanswercheck.ApproveInput{
			Item: card, GoalTitles: []string{"My Goal"}, MaxTier: "operator",
			Why: "spawned by this session", Producer: "11111111-1111-4111-8111-111111111111",
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
		})
		gomega.Expect(out["why"]).To(gomega.Equal("no single recommended option"))
	})

	ginkgo.It("escalates an approve card whose command exceeds the command cap", func() {
		card := map[string]any{
			"answer_mechanism": "message", "interrupt_class": "approve",
			"dedup_key": "command-approval:abc", "target": "goal:My Goal",
			"payload": "Run:\n```\ngit status " + strings.Repeat("x", 2100) + "\n```\n",
			"options": []any{map[string]any{"label": "run it", "recommended": true}, map[string]any{"label": "no"}},
		}
		out := gateanswercheck.DecideApprove(gateanswercheck.ApproveInput{
			Item: card, GoalTitles: []string{"My Goal"}, MaxTier: "operator",
			Why: "spawned by this session", Producer: "11111111-1111-4111-8111-111111111111",
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
		})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(out["command_truncated"]).To(gomega.BeTrue())
	})

	ginkgo.It("truncates question payload and context before the deny-class check", func() {
		const self = "11111111-1111-4111-8111-111111111111"
		const producer = "22222222-2222-4222-8222-222222222222"
		long := strings.Repeat("a", 1600) + " deploy to prod"
		out := gateanswercheck.Decide(gateanswercheck.DecideInput{
			ItemID: "item-1", SelfID: self, Holds: map[string]bool{}, Claims: map[string]string{},
			Allowlist: []permissiontier.AllowlistEntry{},
			TaskFiles: []string{"/vault/25 Tasks/T.md"},
			SpawnEdge: func(_, _ string) (bool, string) { return true, "spawned by this session" },
			MaxTier:   "operator",
			Item: map[string]any{
				"state": "open", "answer_mechanism": "permission", "producer_id": producer,
				"payload": long, "created_at": "2026-12-17T08:00:00Z",
			},
			Sessions: []map[string]any{{
				"id": producer,
				"question": map[string]any{
					"kind": "question", "request_id": "req-q",
					"requested_at": "2026-12-17T08:00:01Z",
					"input": map[string]any{"questions": []any{map[string]any{
						"question": "Which approach?",
						"options": []any{
							map[string]any{"label": "split", "recommended": true},
							map[string]any{"label": "leave"},
						},
					}}},
				},
			}},
		})
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable))
	})
})
