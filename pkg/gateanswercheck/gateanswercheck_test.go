// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/gateanswercheck"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

const sessionID = "11111111-1111-4111-8111-111111111111"

// fakeDecider returns whatever the spec tells it to, so the CLI and ledger arms can be
// exercised without the verdict the later slices own.
type fakeDecider struct {
	verdict map[string]any
	calls   []string
}

func (f *fakeDecider) Decide(_ context.Context, itemID string, _ bool, _ string) (map[string]any, error) {
	f.calls = append(f.calls, itemID)
	return f.verdict, nil
}

var _ = ginkgo.Describe("gate-answer-check slice (a)", func() {
	var (
		dir     string
		environ map[string]string
		stdout  *bytes.Buffer
		stderr  *bytes.Buffer
	)

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		environ = map[string]string{"CLAUDE_CODE_SESSION_ID": sessionID}
		stdout = &bytes.Buffer{}
		stderr = &bytes.Buffer{}
	})

	run := func(argv []string, decider gateanswercheck.Decider) int {
		stdout.Reset()
		stderr.Reset()
		return gateanswercheck.Run(context.Background(), gateanswercheck.Config{
			Environ:    environ,
			LedgerRoot: dir,
			Decider:    decider,
		}, argv, stdout, stderr)
	}

	ginkgo.DescribeTable("refuses the identity it cannot prove",
		func(argSelf string, tableEnviron map[string]string, wantRefusal string) {
			environ = tableEnviron
			code := run([]string{"--self", argSelf, "--item", "a", "--release"}, &fakeDecider{})
			gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitRefused))
			gomega.Expect(stdout.String()).To(gomega.Equal("REFUSED: " + wantRefusal + "\n"))
		},
		ginkgo.Entry("a missing session id", sessionID, map[string]string{},
			"CLAUDE_CODE_SESSION_ID is unset, so this session cannot prove who it is"),
		ginkgo.Entry("a session id that is not a UUID", sessionID,
			map[string]string{"CLAUDE_CODE_SESSION_ID": "not-a-uuid"},
			"CLAUDE_CODE_SESSION_ID is not a session id"),
		ginkgo.Entry("a --self that does not match the environment", "22222222-2222-4222-8222-222222222222",
			map[string]string{"CLAUDE_CODE_SESSION_ID": sessionID},
			"--self does not match CLAUDE_CODE_SESSION_ID; ownership is never taken from an argument"),
	)

	// The usage block is argparse's own, byte for byte: a caller that greps the refusal
	// reads the same two lines whether the Python or the Go answered.
	const usage = "usage: gate-answer-check.py [-h] [--self SELF_ID] [--item ITEM] [--answer]\n" +
		"                            [--expect EXPECT] [--dry] [--by BY]\n" +
		"                            [--max-tier {allowlist,manager,operator}]\n" +
		"                            [--release]\n"

	ginkgo.DescribeTable("refuses a malformed invocation with argparse's own text",
		func(argv []string, wantMessage string) {
			gomega.Expect(run(argv, &fakeDecider{})).To(gomega.Equal(gateanswercheck.ExitRefused))
			gomega.Expect(stderr.String()).To(gomega.Equal(
				usage + "gate-answer-check.py: error: " + wantMessage + "\n"))
		},
		ginkgo.Entry("a --by that is not the supervisor's",
			[]string{"--self", sessionID, "--item", "a", "--by", "operator"},
			"--by must start with 'supervisor:' — a manager never answers in the operator's name"),
		ginkgo.Entry("--release with two items",
			[]string{"--self", sessionID, "--item", "a", "--item", "b", "--release"},
			"--release takes exactly one --item"),
		ginkgo.Entry("no --item",
			[]string{"--self", sessionID},
			"pass --self <this session id> and at least one --item"),
		ginkgo.Entry("--answer without --expect",
			[]string{"--self", sessionID, "--item", "a", "--answer"},
			"--answer takes exactly one --item and its --expect hash"),
	)

	ginkgo.It("books nothing and answers nothing when the ledger is unreadable", func() {
		// An unreadable ledger must not read as "nothing booked": the card it might already
		// hold would be answered twice. Every item is `skip` and Decide is never called.
		ledger := filepath.Join(dir, sessionID+".json")
		gomega.Expect(os.WriteFile(ledger, []byte("not json"), 0o600)).To(gomega.Succeed())
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Answerable}}
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one"}, decider)).
			To(gomega.Equal(gateanswercheck.ExitOK))
		gomega.Expect(decider.calls).To(gomega.BeEmpty())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"verdict":"skip"`))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("the dedup ledger is unreadable"))
	})

	ginkgo.It("refuses --release on an unreadable ledger", func() {
		ledger := filepath.Join(dir, sessionID+".json")
		gomega.Expect(os.WriteFile(ledger, []byte("not json"), 0o600)).To(gomega.Succeed())
		code := run([]string{"--self", sessionID, "--item", "one", "--release"}, &fakeDecider{})
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitRefused))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("REFUSED: the dedup ledger is unreadable"))
	})

	ginkgo.It("skips an item this manager already booked", func() {
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Answerable, "expect": "x"}}
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one"}, decider)).
			To(gomega.Equal(gateanswercheck.ExitOK))
		decider.calls = nil
		stdout.Reset()
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one"}, decider)).
			To(gomega.Equal(gateanswercheck.ExitOK))
		gomega.Expect(decider.calls).To(gomega.BeEmpty(), "a booked card must not be judged twice")
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"verdict":"skip"`))
	})

	ginkgo.It("releases one item, stripping the feed's hst: prefix", func() {
		code := run([]string{"--self", sessionID, "--item", "hst:abc123", "--release"}, &fakeDecider{})
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitOK))
		gomega.Expect(stdout.String()).To(gomega.Equal("{\"item_id\":\"abc123\",\"released\":true}\n"))
	})

	ginkgo.It("prints one verdict line per item and books the answerable ones", func() {
		decider := &fakeDecider{verdict: map[string]any{
			"verdict": gateanswercheck.Answerable, "expect": "deadbeef", "why": "",
		}}
		code := run([]string{"--self", sessionID, "--item", "one", "--item", "two"}, decider)
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitOK))
		gomega.Expect(decider.calls).To(gomega.Equal([]string{"one", "two"}))
		gomega.Expect(stdout.String()).To(gomega.Equal(
			"{\"expect\":\"deadbeef\",\"verdict\":\"answerable\",\"why\":\"\"}\n" +
				"{\"expect\":\"deadbeef\",\"verdict\":\"answerable\",\"why\":\"\"}\n"))
	})

	ginkgo.It("runs the answer arm and records the ledger state its exit implies", func() {
		decider := &fakeDecider{verdict: map[string]any{
			"item_id": "one", "kind": "permission", "verdict": gateanswercheck.Answerable, "expect": "x",
			"tier": "manager",
		}}
		gomega.Expect(os.WriteFile(filepath.Join(dir, sessionID+".json"),
			[]byte(`{"items":{"one":{"state":"checked","verdict":"answerable","expect":"x","at":9999999999}}}`), 0o600)).To(gomega.Succeed())
		var ran []string
		stdout.Reset()
		code := gateanswercheck.Run(context.Background(), gateanswercheck.Config{
			Environ: environ, LedgerRoot: dir, Decider: decider,
			RunAnswer: func(argv []string) int {
				ran = argv
				return 0
			},
		}, []string{"--self", sessionID, "--item", "one", "--answer", "--expect", "x"}, stdout, stderr)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(ran).To(gomega.Equal([]string{
			"claude-wrapper", "attention-answer", "answer", "one",
			"--by", "supervisor:gate-answerer", "--decision", "allow",
		}))
		data, err := os.ReadFile(filepath.Join(dir, sessionID+".json"))
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(string(data)).To(gomega.ContainSubstring(`"state":"answered"`))
	})

	ginkgo.It("keeps the ledger under the session id and drops it on release", func() {
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Escalate, "why": "not this manager's"}}
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one"}, decider)).To(gomega.Equal(gateanswercheck.ExitOK))
		ledger := filepath.Join(dir, sessionID+".json")
		data, err := os.ReadFile(ledger)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(string(data)).To(gomega.ContainSubstring(`"one"`))
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one", "--release"}, decider)).
			To(gomega.Equal(gateanswercheck.ExitOK))
		data, err = os.ReadFile(ledger)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(string(data)).To(gomega.Equal(`{"items":{}}`))
	})

	ginkgo.It("refuses a ledger key that is not a session id", func() {
		_, err := gateanswercheck.LedgerPath("../../etc/passwd", dir)
		gomega.Expect(err).NotTo(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("the expect hashes", func() {
	ginkgo.It("hashes a parked question the way the Python did", func() {
		question := map[string]any{
			"request_id": "req-1",
			"tool_name":  "Bash",
			"input":      map[string]any{"command": "git status"},
		}
		gomega.Expect(gateanswercheck.QuestionHash(question)).
			To(gomega.Equal("21c6dd624e5e388ea99f28bc1c5df154704294ea0b7004d5a640ab8ca350a591"))
	})

	ginkgo.It("hashes HTML characters and integers the way the Python did", func() {
		// Two classes the review caught: Go's encoder escapes `<`, `>` and `&` (Python does
		// not), and every JSON number decodes to float64, which prints `5` where Python's
		// integer prints `5` and its float prints `5.0`. Both silently break `--expect`.
		question := map[string]any{
			"request_id": "req-2",
			"tool_name":  "Bash",
			"input": map[string]any{
				"command": "grep -E 'a<b>&c' f",
				"n":       json.Number("5"),
				"f":       5.0,
			},
		}
		gomega.Expect(gateanswercheck.QuestionHash(question)).
			To(gomega.Equal("bbfd5c08fd92572bf2178b5987ea0138b71b1963478b78552789fed040d99717"))
	})

	ginkgo.It("hashes control characters and numbers the way Python json.dumps does", func() {
		question := map[string]any{
			"request_id": "req-x",
			"tool_name":  "Bash",
			"input": map[string]any{
				"command": "a\b\f\x7f",
				"n":       json.Number("1e2"),
				"m":       json.Number("1234567.0"),
				"f":       json.Number("0.00001"),
			},
		}
		gomega.Expect(gateanswercheck.QuestionHash(question)).
			To(gomega.Equal("b9939c67ea46c565a3ca15bef610cf4ceed2b2369d464027257a34ff8147fcf9"))
	})
	ginkgo.It("leaves a literal backslash-u sequence alone", func() {
		// `json.Marshal("\\u003c")` emits an ESCAPED backslash; consuming its second byte as
		// an HTML escape would turn the literal text into `<` and break the hash.
		question := map[string]any{
			"request_id": "req-3",
			"tool_name":  "Bash",
			"input":      map[string]any{"command": `printf '\u003c' | cat`},
		}
		gomega.Expect(gateanswercheck.QuestionHash(question)).
			To(gomega.Equal("783c789af16e1a7edc9788aed5fcc1d9e9352bf6e7cbf6df4ddd3542707b4f74"))
	})

	ginkgo.It("hashes a pick card the way the Python did", func() {
		item := map[string]any{
			"item_id": "item-1",
			"payload": "pick — 1. a 2. b",
			"options": []any{map[string]any{"label": "a"}, map[string]any{"label": "b"}},
		}
		gomega.Expect(gateanswercheck.PickHash(item)).
			To(gomega.Equal("f70241f64869c091ccd1e24c891a881b223175d61c36dc3f60bc879afbac223b"))
	})
})

var _ = ginkgo.Describe("the --max-tier ceiling", func() {
	ginkgo.DescribeTable("reads a tier against the path's ceiling",
		func(reading map[string]any, maxTier, wantVerdict, wantWhy string) {
			verdict, why := gateanswercheck.TierCeiling(reading, maxTier)
			gomega.Expect(verdict).To(gomega.Equal(wantVerdict))
			gomega.Expect(why).To(gomega.Equal(wantWhy))
		},
		ginkgo.Entry("an operator-tier card is escalated, never settled",
			map[string]any{"tier": "operator", "reason": "writes outside the worktree"}, "manager",
			gateanswercheck.Escalate, "operator tier: writes outside the worktree"),
		ginkgo.Entry("an unknown tier reads as operator",
			map[string]any{"tier": "sorcery"}, "manager",
			gateanswercheck.Escalate, `unknown tier "sorcery" reads as operator`),
		ginkgo.Entry("a manager card is above an allowlist-only caller's ceiling",
			map[string]any{"tier": "manager"}, "allowlist",
			gateanswercheck.Skip, `tier "manager" is above this path's ceiling "allowlist" — left for the gate-answerer`),
		ginkgo.Entry("a manager card is inside the default ceiling",
			map[string]any{"tier": "manager"}, "operator", "", ""),
		ginkgo.Entry("an allowlist card is inside an allowlist ceiling",
			map[string]any{"tier": "allowlist"}, "allowlist", "", ""),
	)
})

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

	// The 2026-12-22 card shape (c098f4a8fb1517040246507ecf9c808b): stored risk `risk`,
	// interrupt_class approve, target fleet, a command-approval key, and one recommended
	// option `run it`. The fleet manager's answerer must leave it for the operator.
	ginkgo.It("escalates a risk-class approve card for a fleet target — the 2026-12-22 card shape", func() {
		item := card(func(m map[string]any) {
			m["item_id"] = "c098f4a8fb1517040246507ecf9c808b"
			m["risk"] = "risk"
			m["target"] = "fleet"
			m["dedup_key"] = "command-approval:2a29bb40242e0cd2bc83415c638306c3476558dd"
			m["payload"] = "Validation of the atomic-signing fix:\n\n```\nbrew reinstall --cask claude-wrapper\n```\n\ncwd: `/work`"
			m["options"] = []any{
				map[string]any{"label": "run it", "recommended": true},
				map[string]any{"label": "no"},
			}
		})
		input := in(item)
		input.GoalTitles = nil
		input.IsFleetManager = true
		out := gateanswercheck.DecideApprove(input)
		gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(out["why"]).To(gomega.ContainSubstring("risk"))
	})

	ginkgo.It("escalates a risk-class approve card whatever its target", func() {
		goalOut := gateanswercheck.DecideApprove(in(card(func(m map[string]any) {
			m["risk"] = "risk"
		})))
		gomega.Expect(goalOut["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(goalOut["why"]).To(gomega.ContainSubstring("risk"))

		topicInput := in(card(func(m map[string]any) {
			m["risk"] = "risk"
			m["target"] = "topic:My Topic"
		}))
		topicInput.GoalTitles = nil
		topicInput.TopicTitles = []string{"My Topic"}
		topicOut := gateanswercheck.DecideApprove(topicInput)
		gomega.Expect(topicOut["verdict"]).To(gomega.Equal(gateanswercheck.Escalate))
		gomega.Expect(topicOut["why"]).To(gomega.ContainSubstring("risk"))
	})

	ginkgo.It("keeps answering approve cards whose risk is absent or lower than risk", func() {
		for _, risk := range []any{nil, "", "routine", "decision"} {
			out := gateanswercheck.DecideApprove(in(card(func(m map[string]any) { m["risk"] = risk })))
			gomega.Expect(out["verdict"]).To(gomega.Equal(gateanswercheck.Answerable), "risk %v", risk)
		}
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

var _ = ginkgo.Describe("the session-token arm", func() {
	items := []map[string]any{
		{"item_id": "a", "producer_id": "abcdef12-3456-4789-8abc-def012345678"},
		{"item_id": "b", "producer_id": "abcdef12-9999-4999-8999-999999999999"},
		{"item_id": "c", "producer_id": "99999999-3456-4789-8abc-def012345678"},
		{"item_id": "d"},
	}

	ginkgo.It("resolves an 8-hex prefix to every item that session produced", func() {
		got := gateanswercheck.ExpandSessionToken("abcdef12", items)
		gomega.Expect(got).To(gomega.HaveLen(2))
		gomega.Expect(got[0]["item_id"]).To(gomega.Equal("a"))
		gomega.Expect(got[1]["item_id"]).To(gomega.Equal("b"))
	})

	ginkgo.It("resolves a full session id to exactly that session's items", func() {
		got := gateanswercheck.ExpandSessionToken("abcdef12-9999-4999-8999-999999999999", items)
		gomega.Expect(got).To(gomega.HaveLen(1))
		gomega.Expect(got[0]["item_id"]).To(gomega.Equal("b"))
	})

	ginkgo.It("returns nothing for a pane id, so the tab-gate skip is unchanged", func() {
		gomega.Expect(gateanswercheck.ExpandSessionToken("117", items)).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores an item with no producer", func() {
		gomega.Expect(gateanswercheck.ExpandSessionToken("abcdef12", items)).NotTo(gomega.ContainElement(
			gomega.HaveKeyWithValue("item_id", "d")))
	})
})

var _ = ginkgo.Describe("the ledger directory's confinement", func() {
	ginkgo.It("honours an override under ~/.claude/state", func() {
		root := filepath.Join(mustHome(), ".claude", "state", "elsewhere")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", root)
		gomega.Expect(gateanswercheck.LedgerDir()).To(gomega.HaveSuffix(filepath.Join(".claude", "state", "elsewhere")))
	})

	ginkgo.It("refuses an override outside ~/.claude/state, so a ledger cannot overwrite settings.json", func() {
		// The Python's confined(): an unconfined override is a write anywhere the user can
		// write, and `~/.claude` is where settings.json lives.
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", filepath.Join(mustHome(), ".claude"))
		gomega.Expect(gateanswercheck.LedgerDir()).To(gomega.HaveSuffix(filepath.Join("claude-supervisor", "gate-answer")))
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

var _ = ginkgo.Describe("RunsScriptFile", func() {
	allowlist := func() []permissiontier.AllowlistEntry {
		raw, err := os.ReadFile(filepath.Join("..", "..", "server", "manager-allowlist.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var document struct {
			Entries []permissiontier.AllowlistEntry `json:"entries"`
		}
		gomega.Expect(json.Unmarshal(raw, &document)).To(gomega.Succeed())
		return document.Entries
	}
	ginkgo.It("catches script files and wrappers", func() {
		for _, cmd := range []string{
			"bash x.sh", "sh ./run.sh", "python3 tool.py", "python3 -m pytest", "./x",
			"cd /work/repo && ./build", "node scripts/a.mjs", "env FOO=1 python3 f.py",
			"ls && /work/repo/scripts/do.sh", "echo $(python3 g.py)",
			"python3 - <<'EOF'\nprint(1)\nEOF",
			"bash -c './evil.sh'", "sh -c 'sh x.sh'", "ls; bash -c ./x.sh",
			"python3 -c 'exec(open(\"f.py\").read())'", "python3 -c 'import evil'",
			"node -e 'require(\"./x\")'", "bash<x.sh", "xargs bash < list",
			"xargs -I{} sh {}", "find . -name '*.sh' -exec sh {} \\;", "find . -execdir ./x \\;",
			"env -S 'python3 f.py'", "uv run tool.py", "npx some-tool",
			"git -c alias.x='!sh x.sh' x", "git -c core.pager='!./p' log", "env>out bash x.sh", "bash -c'./evil.sh'", "python3 -c'import os'", "env -u FOO python3 f.py", "timeout -s KILL 30 python3 f.py", "nice -n 10 python3 f.py", "stdbuf -oL python3 f.py", "setsid bash x.sh", "env FOO=1 timeout 10 python3 f.py", "env '-u' FOO python3 f.py", "timeout '-s' KILL 30 python3 f.py", "node --eval='require(\"x\")'", "perl -E'print 1'", "php -r'echo 1;'", "env 2>/dev/null -u FOO python3 evil.py", "env -u>out FOO python3 evil.py", "! env -u FOO python3 evil.py", "env>out -u FOO python3 evil.py", "timeout>out -s KILL 30 python3 evil.py", "stdbuf>out -o L python3 evil.py", "exec -a fake python3 evil.py", "python3 -mpytest", "python3 -mevil", "node -p'1+1'", "ts-node -e'code'", "tsx -e'code'", "FOO=1 python3 evil.py", "FOO=1 bash x.sh", "FOO=1 env FOO=2 python3 evil.py", "bash -c 'ls > /dev/null && python3 evil.py'", "bash -c 'ls < /dev/null && python3 evil.py'", "caffeinate python3 f.py", "flock /tmp/l python3 f.py", "strace -o out python3 f.py", "watch python3 f.py", "env -iS'python3 f.py'", "sh -s", "bash -s", "python3 -u <<'EOF'\nprint(1)\nEOF", "python3 -u <evil.py", "cat evil.py | python3 -u", "bash -eu <<EOF\nbash evil.sh\nEOF", "cat <<EOF\n$(bash evil.sh)\nEOF", "env -iu FOO python3 evil.py", "timeout -vs KILL 30 python3 evil.py", "exec -ca fake bash x.sh", "> /tmp/out bash x.sh", "2>&1 python3 evil.py", "/tmp/evil", "/work/repo/scripts/do", "/tmp/git status", "./git status", "/tmp/xargs ls", "/tmp/find .", "./env FOO=1 python3 f.py", "/tmp/env python3 f.py", "./watch python3 f.py", "/tmp/flock /tmp/l python3 f.py", "watch /tmp/evil", "flock /tmp/lock /tmp/evil", "strace /tmp/evil", "watch scripts/do", "watch $CMD", "xargs /tmp/evil", "xargs scripts/do", "xargs $CMD", "git rebase --exec 'bash evil.sh'", "git rebase -x bash", "git bisect run bash evil.sh", "git submodule foreach 'bash evil.sh'", "function f { bash evil.sh; }; f", "time ! bash evil.sh", "trap 'bash evil.sh' EXIT", "bash >& -c ls", "BASH_ENV=evil bash -c 'ls'", "BASH_ENV+=evil bash -c 'ls'", "LD_PRELOAD=evil bash -c 'true'", "PATH=evil ls", "arch -x86_64 bash x.sh", "xcrun bash x.sh", "sandbox-exec -f p bash x.sh", "BASH x.sh", "timeout --sig KILL 5 bash x.sh", "env --uns FOO python3 f.py", "env --argv0 x python3 f.py", "nice --adjust 10 python3 f.py", "git -c core.hooksPath=/tmp/h status", "git -c core.sshCommand=ssh status", "git -c sequence.editor=vim rebase", "git -c gpg.program=gpg log", "git -c mergetool.meld.cmd=meld merge", "git -c difftool.meld.cmd=meld diff", "env --split 'bash x.sh'", "env --spl='bash x.sh'", "GIT_CONFIG_COUNT=1 git status", "GIT_CONFIG_PARAMETERS='alias.x=!sh x.sh' git x", "GIT_CONFIG_GLOBAL=/tmp/evil git status", "bash&>out x.sh", "bash -C ls", "csh x.sh", "tcsh -c 'bash x.sh'", "git config alias.x '!sh x.sh'", "git config --global core.pager '!./p'", "git --config-env=alias.x=FOO x", "git --config-env alias.x=FOO x", "coproc bash x.sh", "coproc mycop { bash x.sh; }", "git config core.sshCommand ssh status", "git config core.hooksPath /tmp/hooks status", "git config core.pager less log", "\"`echo bash`\" x.sh", "env A-B=1 python3 f.py", "env 'BASH_FUNC_ls%%=() { bash evil.sh; }' bash -c 'ls'", "git --git-di /tmp rebase --exec 'bash evil.sh'", "git --attr-source HEAD rebase --exec 'bash evil.sh'", "git --super-prefix x rebase --exec 'bash evil.sh'", "git --config-e=alias.x=FOO x", "git --exec-p=/tmp/evil status", "git -c 'merge.foo.driver=$EVIL' merge", "git -c 'pager.log=$EVIL' log", "git -c gpg.ssh.program=/tmp/evil log", "git -c remote.origin.uploadpack=/tmp/evil fetch", "ls \"$\\\n(bash x.sh)\"", "EDITOR='sh x.sh' git commit", "VISUAL=sh git commit", "GOFLAGS=-toolexec=/tmp/x go test ./...", "MAKEFLAGS='-f /tmp/evil.mk' make test", "echo \"a\\\" '$\\\n(bash x.sh)\"", "sudo bash x.sh", "doas bash x.sh", "su -c 'bash x.sh'", "git -c core.askpass=evil fetch", "git -c core.alternateRefsCommand=evil fetch", "echo hi # <<X\necho \"$\\\n(bash evil.sh)\"", "echo $((1<<2))\necho \"$\\\n(bash evil.sh)\"", "echo <<2\necho \"$\\\n(bash evil.sh)\"", "printf 'evil.sh' | xargs git -c alias.x=!bash x", "xargs -n 1 sh x.sh", "xargs -0 bash x.sh", "xargs --replace bash -c id", "xargs --eof bash -c id", "xargs --max-lines bash -c id", "xargs --replace=FOO bash -c id", "bash<<<./evil.sh", "python3<<<./evil.sh", "time { env python3 evil.py; }", "time ! env python3 evil.py", "time ! FOO=1 bash x.sh", "git rebase -ix 'bash evil.sh'", "git rebase --exe 'bash evil.sh'", "git difftool --extcmd='bash evil.sh'", "git --exec-path=/tmp/evil status", "cat <<EOF\n$\\\n(bash evil.sh)\nEOF", "python2 evil.py", "nodejs evil.js", "pypy3 evil.py", "Rscript x.R", "pwsh x.ps1", "tclsh x.tcl", "LD_AUDIT=/tmp/evil.so ls", "NODE_OPTIONS='--require /tmp/evil.js' npm test", "PERL5OPT=-Mevil perl x", "RUBYOPT=-revil ruby x", "awk 'BEGIN{system(\"bash x.sh\")}'", "lua x.lua", "busybox sh x.sh", "BASH_ENV='evil\nx' bash -c 'true'", "bash&>>out x.sh", "/opt/homebrew/bin/git status", "env BASH_ENV=evil bash -c 'ls'", "bash -- -c ls", "bash --rcfile /tmp/evil -c 'ls'", "bash -i -c 'ls'", ">| out bash x.sh", "{fd}>out bash x.sh", "env - python3 f.py", "/usr/bin/evil.sh", "timeout -- 30 bash x.sh", "timeout 1h30m bash x.sh", "git -c alias.x='rebase --exec=sh' x", "env 2> /dev/null -u FOO python3 evil.py", "bash script.sh -c ls", "watch -n 1 'bash script'", "parallel -j 2 'python3 -c \"print(1)\"'", "script -q /tmp/log 'bash x'", "flock /tmp/l env -S 'bash script'", "env $(echo bash) x.sh", "env $FOO x.sh", "git -c diff.external='bash x.sh' diff", "git -c core.fsmonitor='bash x.sh' status", "osascript evil.scpt", "find . -name '*.md'",
		} {
			gomega.Expect(gateanswercheck.RunsScriptFile(cmd, allowlist())).To(gomega.BeTrue(), cmd)
		}
	})
	ginkgo.It("allows inline programs and plain commands", func() {
		for _, cmd := range []string{
			"ls -la /tmp", "bash -c 'ls -la /tmp'", "bash -lc 'ls'", "bash -ec 'ls'", "git -C /work/repo status", "jq . f.json",
			"/usr/bin/git log", "xargs -n 1 grep foo", "grep time -o file", "env -u FOO ls", "nice -n 10 ls", "time -o out ls", "timeout -s TERM 5 ls", "timeout 30 ls", "stdbuf -oL ls", "setsid ls", "env -i ls", "env -uSOMEVAR ls", "env -uPS4 ls", "env -C/tmp/Safe ls", "grep 'PATH=' file", "echo PATH=1", "cat <<'EOF'\n$(bash evil.sh)\nEOF", "cat <<EOF\nhello\nEOF", "git -c color.ui=always status", "echo hi >| out bash x.sh", "echo hi >| /tmp/out.sh bash", "echo hi >| /tmp/out.sh",
		} {
			gomega.Expect(gateanswercheck.RunsScriptFile(cmd, allowlist())).To(gomega.BeFalse(), cmd)
		}
	})
})

var _ = ginkgo.Describe("path confinement and ceiling edges", func() {
	ginkgo.It("refuses a write through a symlink into ~/.claude", func() {
		home, err := os.UserHomeDir()
		gomega.Expect(err).To(gomega.BeNil())
		work := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.Symlink(filepath.Join(home, ".claude"), filepath.Join(work, "link"))).To(gomega.Succeed())
		why := gateanswercheck.WriteTargetRefusal("Write",
			map[string]any{"file_path": filepath.Join(work, "link", "settings.json")}, work)
		gomega.Expect(why).To(gomega.Equal("write into ~/.claude is operator-only"))
	})
	ginkgo.It("resolves .. after a symlink", func() {
		home, err := os.UserHomeDir()
		gomega.Expect(err).To(gomega.BeNil())
		work := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.Symlink(filepath.Join(home, ".claude"), filepath.Join(work, "link"))).To(gomega.Succeed())
		why := gateanswercheck.WriteTargetRefusal("Write",
			map[string]any{"file_path": work + "/link/../settings.json"}, work)
		gomega.Expect(why).NotTo(gomega.BeEmpty())
	})
	ginkgo.It("refuses an unknown max tier", func() {
		verdict, why := gateanswercheck.TierCeiling(map[string]any{"tier": "manager"}, "bogus")
		gomega.Expect(verdict).To(gomega.Equal(gateanswercheck.Skip))
		gomega.Expect(why).To(gomega.ContainSubstring("unknown max tier"))
	})
})

var _ = ginkgo.Describe("Main", func() {
	ginkgo.It("treats an unreadable store as unreadable, not as a 404 session token", func() {
		selfID := "11111111-1111-4111-8111-111111111111"
		tmp := ginkgo.GinkgoT().TempDir()
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer store.Close()
		wrapper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer wrapper.Close()
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", selfID)
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", store.URL)
		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_URL", wrapper.URL)
		ginkgo.GinkgoT().Setenv("OBSIDIAN_DIR", filepath.Join(tmp, "obsidian"))
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
		holds := filepath.Join(tmp, "holds.json")
		gomega.Expect(os.WriteFile(holds, []byte(`{"holds":{}}`), 0o600)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", holds)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", "")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WORKER_MANAGER_DIR", filepath.Join(tmp, "wm"))
		var stdout, stderr bytes.Buffer
		code := gateanswercheck.Main(context.Background(),
			[]string{"--self", selfID, "--item", "abcdef12"}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"verdict":"skip"`))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("store unreadable"))
	})
	ginkgo.It("answers a real pick card through the HTTP store and vault walk", func() {
		selfID := "11111111-1111-4111-8111-111111111111"
		producer := "22222222-2222-4222-8222-222222222222"
		tmp := ginkgo.GinkgoT().TempDir()
		vault := filepath.Join(tmp, "obsidian", "vault", "25 Tasks")
		gomega.Expect(os.MkdirAll(vault, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(vault, "T.md"),
			[]byte("---\nclaude_session_id: "+producer+"\n---\n"), 0o600)).To(gomega.Succeed())
		item := map[string]any{
			"item_id": "item-1", "state": "open", "answer_mechanism": "message",
			"interrupt_class": "pick", "producer_kind": "session", "producer_id": producer,
			"payload": "pick — 1. split (recommended) · 2. leave",
			"options": []any{
				map[string]any{"label": "split", "recommended": true},
				map[string]any{"label": "leave"},
			},
		}
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1.0/attention/item-1":
				_ = json.NewEncoder(w).Encode(item)
			case "/api/1.0/session-ledger":
				_, _ = w.Write([]byte(`[{"session_id":"` + producer + `","spawner_session_id":"` + selfID + `"}]`))
			case "/api/1.0/attention":
				_, _ = w.Write([]byte(`[]`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer store.Close()
		wrapper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[]`))
		}))
		defer wrapper.Close()
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", selfID)
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", store.URL)
		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_URL", wrapper.URL)
		ginkgo.GinkgoT().Setenv("OBSIDIAN_DIR", filepath.Join(tmp, "obsidian"))
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
		holds := filepath.Join(tmp, "holds.json")
		gomega.Expect(os.WriteFile(holds, []byte(`{"holds":{}}`), 0o600)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", holds)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", "")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WORKER_MANAGER_DIR", filepath.Join(tmp, "wm"))
		var stdout, stderr bytes.Buffer
		code := gateanswercheck.Main(context.Background(),
			[]string{"--self", selfID, "--item", "item-1"}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"verdict":"answerable"`))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"kind":"pick"`))
	})
	ginkgo.It("finds a brief in a vault absent from vault-cli config", func() {
		selfID := "11111111-1111-4111-8111-111111111111"
		producer := "22222222-2222-4222-8222-222222222222"
		tmp := ginkgo.GinkgoT().TempDir()
		root := filepath.Join(tmp, "obsidian")
		configured := filepath.Join(root, "configured")
		gomega.Expect(os.MkdirAll(filepath.Join(configured, "custom tasks"), 0o750)).To(gomega.Succeed())
		unconfigured := filepath.Join(root, "unconfigured", "25 Tasks")
		gomega.Expect(os.MkdirAll(unconfigured, 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(unconfigured, "T.md"),
			[]byte("---\nclaude_session_id: "+producer+"\n---\n"), 0o600)).To(gomega.Succeed())
		bin := filepath.Join(tmp, "bin")
		gomega.Expect(os.MkdirAll(bin, 0o750)).To(gomega.Succeed())
		script := "#!/bin/sh\nprintf '%s' '[{\"path\":\"" + configured + "\",\"tasks_dir\":\"custom tasks\",\"goals_dir\":\"custom goals\"}]'\n"
		gomega.Expect(os.WriteFile(filepath.Join(bin, "vault-cli"), []byte(script), 0o700)).To(gomega.Succeed())
		item := map[string]any{
			"item_id": "item-2", "state": "open", "answer_mechanism": "message",
			"interrupt_class": "pick", "producer_kind": "session", "producer_id": producer,
			"payload": "pick — 1. split (recommended) · 2. leave",
			"options": []any{
				map[string]any{"label": "split", "recommended": true},
				map[string]any{"label": "leave"},
			},
		}
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1.0/attention/item-2":
				_ = json.NewEncoder(w).Encode(item)
			case "/api/1.0/session-ledger":
				_, _ = w.Write([]byte(`[{"session_id":"` + producer + `","spawner_session_id":"` + selfID + `"}]`))
			case "/api/1.0/attention":
				_, _ = w.Write([]byte(`[]`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer store.Close()
		wrapper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[]`))
		}))
		defer wrapper.Close()
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", selfID)
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", store.URL)
		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_URL", wrapper.URL)
		ginkgo.GinkgoT().Setenv("OBSIDIAN_DIR", root)
		ginkgo.GinkgoT().Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
		holds := filepath.Join(tmp, "holds.json")
		gomega.Expect(os.WriteFile(holds, []byte(`{"holds":{}}`), 0o600)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", holds)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", "")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WORKER_MANAGER_DIR", filepath.Join(tmp, "wm"))
		var stdout, stderr bytes.Buffer
		code := gateanswercheck.Main(context.Background(),
			[]string{"--self", selfID, "--item", "item-2"}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"verdict":"answerable"`))
	})
})
