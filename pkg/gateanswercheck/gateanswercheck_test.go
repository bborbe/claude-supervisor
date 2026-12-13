// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/gateanswercheck"
)

func TestGateAnswerCheck(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "gate-answer-check suite")
}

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
		ginkgo.Entry("a --max-tier outside argparse's choices",
			[]string{"--self", sessionID, "--item", "a", "--max-tier", "bogus"},
			"argument --max-tier: invalid choice: 'bogus' (choose from 'allowlist', 'manager', 'operator')"),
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

	ginkgo.It("refuses to answer anything in slice (a)", func() {
		// The answer arm belongs to a later slice; a port that answered here without the
		// checks would release a park nothing verified. The card is booked first, so the
		// refusal under test is the unported arm and not the ledger gate.
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Answerable, "expect": "x"}}
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one"}, decider)).
			To(gomega.Equal(gateanswercheck.ExitOK))
		code := run([]string{"--self", sessionID, "--item", "one", "--answer", "--expect", "x"}, decider)
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitNotAnswered))
		gomega.Expect(stdout.String()).To(gomega.HaveSuffix("NOT_ANSWERED: the answer arm is not ported yet\n"))
	})

	ginkgo.It("refuses --answer on a card this manager never booked checked", func() {
		// The Python requires the card to be booked `checked`/`answerable` BEFORE it may be
		// answered. Without that gate an --answer run settles a card nothing judged — the
		// park is released on the strength of a verdict that never ran.
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Answerable, "expect": "x"}}
		code := run([]string{"--self", sessionID, "--item", "one", "--answer", "--expect", "x"}, decider)
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitNotAnswered))
		gomega.Expect(decider.calls).To(gomega.BeEmpty(), "nothing may be judged on the answer path")
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"verdict":"skip"`))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(
			"not checked answerable by this manager first (ledger: no entry)"))
	})

	ginkgo.It("refuses --answer when the ledger is unreadable", func() {
		// An unreadable ledger holds no entry at all, so the gate above would otherwise read
		// it as "nothing booked" and answer — the same fail-open the check path closes.
		ledger := filepath.Join(dir, sessionID+".json")
		gomega.Expect(os.WriteFile(ledger, []byte("not json"), 0o600)).To(gomega.Succeed())
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Answerable, "expect": "x"}}
		code := run([]string{"--self", sessionID, "--item", "one", "--answer", "--expect", "x"}, decider)
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitNotAnswered))
		gomega.Expect(decider.calls).To(gomega.BeEmpty())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("(ledger: ledger-unreadable)"))
	})

	ginkgo.It("lets --answer through once the card is booked checked and answerable", func() {
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Answerable, "expect": "x"}}
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one"}, decider)).
			To(gomega.Equal(gateanswercheck.ExitOK))
		decider.calls = nil
		code := run([]string{"--self", sessionID, "--item", "one", "--answer", "--expect", "x"}, decider)
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitNotAnswered))
		gomega.Expect(decider.calls).To(gomega.Equal([]string{"one"}),
			"the booked card reaches the decider; only the unported answer arm refuses it")
	})

	ginkgo.It("refuses --answer on a card booked escalate", func() {
		// `escalate` is not `answerable`, so it must not be answerable either.
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Escalate, "why": "not mine"}}
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one"}, decider)).
			To(gomega.Equal(gateanswercheck.ExitOK))
		decider.calls = nil
		code := run([]string{"--self", sessionID, "--item", "one", "--answer", "--expect", "x"}, decider)
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitNotAnswered))
		gomega.Expect(decider.calls).To(gomega.BeEmpty())
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("(ledger: checked)"))
	})

	ginkgo.It("refuses to run with no decider wired", func() {
		// A nil interface dereference would panic and take the run down; the Python has no
		// equivalent, so this is a Go-only refusal that must still be reported, not crash.
		code := run([]string{"--self", sessionID, "--item", "one"}, nil)
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitRefused))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("no decider is wired"))
	})

	ginkgo.It("books nothing on --dry", func() {
		// `--dry` is the rehearsal arm: it must print the verdict and leave the ledger alone,
		// or a rehearsal would consume the card it was only meant to preview.
		decider := &fakeDecider{verdict: map[string]any{"verdict": gateanswercheck.Answerable, "expect": "x"}}
		gomega.Expect(run([]string{"--self", sessionID, "--item", "one", "--dry"}, decider)).
			To(gomega.Equal(gateanswercheck.ExitOK))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring(`"verdict":"answerable"`))
		ledger := filepath.Join(dir, sessionID+".json")
		data, err := os.ReadFile(ledger)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(string(data)).To(gomega.Equal(`{"items":{}}`))
	})

	ginkgo.It("refuses a release whose ledger write did not land", func() {
		// The Python's `with Ledger(...)` saves on exit and the OSError propagates, so a
		// release that did not write is never reported as success. A deferred Close cannot
		// carry that — `return` has already happened — so the arm saves and checks itself.
		// `.tmp` is pre-created as a DIRECTORY, so the atomic write's temp file cannot be
		// written and Save fails for a reason the run cannot paper over.
		// The atomic write's temp name is `<ledger>.<pid>.tmp`; pre-creating THAT as a
		// directory makes the write fail for a reason the run cannot paper over.
		tmp := filepath.Join(dir, fmt.Sprintf("%s.%d.tmp", sessionID+".json", os.Getpid()))
		gomega.Expect(os.MkdirAll(tmp, 0o750)).To(gomega.Succeed())
		code := run([]string{"--self", sessionID, "--item", "abc123", "--release"}, &fakeDecider{})
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitRefused))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("REFUSED:"))
		gomega.Expect(stdout.String()).NotTo(gomega.ContainSubstring(`"released":true`))
	})

	ginkgo.It("answers -h with argparse's own help on stdout", func() {
		// `-h` goes to STDOUT with exit 0, where a refusal goes to stderr with exit 2 — a
		// manager asking what the flags are is not mis-invoking. Pinned against the Python's
		// own output, captured in testdata/help.txt.
		expected, err := os.ReadFile("testdata/help.txt")
		gomega.Expect(err).To(gomega.BeNil())
		code := run([]string{"-h"}, &fakeDecider{})
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitOK))
		gomega.Expect(stdout.String()).To(gomega.Equal(string(expected)))
		gomega.Expect(stderr.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("accepts argparse's --flag=value form", func() {
		// argparse takes `--item=a` as `--item a`; a parser that only splits on whitespace
		// refuses the equals form as an unknown flag, which the Python never did.
		code := run([]string{"--self=" + sessionID, "--item=hst:abc123", "--release"}, &fakeDecider{})
		gomega.Expect(code).To(gomega.Equal(gateanswercheck.ExitOK))
		gomega.Expect(stdout.String()).To(gomega.Equal("{\"item_id\":\"abc123\",\"released\":true}\n"))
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

	ginkgo.It("renders a float the way Python's repr does", func() {
		// Go's `'g'` verb goes exponential at an exponent of 6 where Python stays fixed to a
		// decimal point at position 16, so `1234567.0` and `1e16` are the cases a naive port
		// gets wrong. The payload and the expected hash are
		// `json.dumps(..., sort_keys=True)` over this exact object, captured from the Python.
		question := map[string]any{
			"request_id": "req-4",
			"tool_name":  "Bash",
			"input": map[string]any{
				"a": 1234567.0,
				"b": 1750000000.123,
				"c": 1e20,
				"d": 1.5e-7,
				"e": math.Copysign(0, -1),
				"f": 0.0001,
				"g": 1e16,
			},
		}
		gomega.Expect(gateanswercheck.QuestionHash(question)).
			To(gomega.Equal("c18dafa8c0d8af1aa1d4d9ccdc68c9d6fe4bf0caece6693e6d4bbc15a8891c8d"))
	})

	ginkgo.It("hashes a typed list, map and int the way the Python did", func() {
		// The encoder enumerates these shapes rather than falling through to `json.Marshal`,
		// whose compact separators (`["a","b"]`) are not Python's (`["a", "b"]`). A caller
		// that built its input in Go rather than decoding it would otherwise hash different
		// bytes for the same value.
		question := map[string]any{
			"request_id": "req-5",
			"tool_name":  "Bash",
			"input": map[string]any{
				"list": []string{"a", "b"},
				"map":  map[string]string{"k": "v"},
				"n":    int64(7),
			},
		}
		gomega.Expect(gateanswercheck.QuestionHash(question)).
			To(gomega.Equal("afadc6ffa7e325e73b704eb120e481e676838b10edee0bee19eb2b36b7ec9cc9"))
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

var _ = ginkgo.Describe("the ledger directory", func() {
	// home is the resolved home: `realPath` resolves symlinks, so a symlinked home would
	// otherwise make every comparison below disagree for a reason unrelated to confinement.
	home := func() string {
		dir, err := os.UserHomeDir()
		gomega.Expect(err).To(gomega.BeNil())
		if resolved, resolveErr := filepath.EvalSymlinks(dir); resolveErr == nil {
			return resolved
		}
		return dir
	}

	ginkgo.It("honours an override that resolves under ~/.claude/state", func() {
		target := filepath.Join(home(), ".claude", "state", "gate-answer-test")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", target)
		gomega.Expect(gateanswercheck.LedgerDir()).To(gomega.Equal(target))
	})

	ginkgo.It("expands a ~ in the override", func() {
		ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", "~/.claude/state/gate-answer-test")
		gomega.Expect(gateanswercheck.LedgerDir()).
			To(gomega.Equal(filepath.Join(home(), ".claude", "state", "gate-answer-test")))
	})

	ginkgo.DescribeTable("ignores an override that escapes the state tree",
		func(value string) {
			ginkgo.GinkgoT().Setenv("SUPERVISOR_GATE_ANSWER_DIR", value)
			// The Python's `confined()`: an unconfined override is a write anywhere the user
			// can write — a ledger pointed at `~/.claude` overwrites `settings.json`.
			gomega.Expect(gateanswercheck.LedgerDir()).
				To(gomega.Equal(filepath.Join(home(), ".claude", "state", "gate-answer")))
		},
		ginkgo.Entry("an absolute path elsewhere", "/tmp/gate-answer"),
		ginkgo.Entry("a traversal out of the tree", "~/.claude/state/../../evil"),
		ginkgo.Entry("the parent of the state tree", "~/.claude"),
	)
})
