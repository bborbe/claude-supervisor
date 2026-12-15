// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package stuckheal decides the heal for a stuck headless worker — and never
// performs it itself. It is the Go home of `scripts/stuck-heal.py`.
//
// The heal runs through the supervisor's `spawn_agent` MCP tool, which only a
// Claude session can call, so `Heal` takes its effects as injected functions and
// the CLI prints the action for a manager to execute.
package stuckheal

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

// Action is one of the three actions the ladder can name.
type Action string

const (
	ActionResumeHeadless    Action = "resume-headless"
	ActionReopenInteractive Action = "reopen-interactive"
	ActionReportOnly        Action = "report-only"
)

// AllActions is every action the ladder can return.
var AllActions = []Action{ActionResumeHeadless, ActionReopenInteractive, ActionReportOnly}

// Kind is a stuck cause. A parked judgement gate is never healed.
type Kind string

const (
	KindStreamClosed       Kind = "stream-closed"
	KindPermissionChannel  Kind = "permission-channel"
	KindIdleNoWait         Kind = "idle-no-wait"
	KindBlockedCloser      Kind = "blocked-closer"
	KindPermissionFailures Kind = "permission-failures"
)

// The two refusals the card check prints first.
const (
	RefusalOpenCard         = "open-card"
	RefusalStoreUnreachable = "store-unreachable"
)

// HealableKinds are the deaths this heals. An unrecognised kind is reported.
var HealableKinds = []Kind{KindStreamClosed, KindPermissionChannel, KindIdleNoWait}

// KindChoices is the accepted `--kind` vocabulary.
var KindChoices = []Kind{
	KindStreamClosed, KindPermissionChannel, KindIdleNoWait,
	KindBlockedCloser, KindPermissionFailures,
}

// Decide returns the action for a death of kind, given deaths prior headless
// resumes.
//
// `deaths` counts HEADLESS RESUMES, not deaths, and from the real ledger it is
// only ever 0 or 1. Any non-zero value is the interactive rung — never a second
// headless resume. A kind outside HealableKinds is report-only.
func Decide(kind string, deaths int) string {
	healable := false
	for _, k := range HealableKinds {
		if string(k) == kind {
			healable = true
			break
		}
	}
	if !healable {
		return string(ActionReportOnly)
	}
	if deaths == 0 {
		return string(ActionResumeHeadless)
	}
	return string(ActionReopenInteractive)
}

// StoreURL resolves the attention store base URL: the override, then
// `$ATTENTION_STORE_URL`, then localhost.
func StoreURL(endpoint string) string {
	if base := strings.TrimSpace(endpoint); base != "" {
		return strings.TrimRight(base, "/")
	}
	if env := strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return "http://localhost:18080"
}

// StoreTimeout resolves the store read timeout: `$ATTENTION_STORE_TIMEOUT`, then 3s.
func StoreTimeout() time.Duration {
	if env := strings.TrimSpace(os.Getenv("ATTENTION_STORE_TIMEOUT")); env != "" {
		if seconds, err := strconv.ParseFloat(env, 64); err == nil &&
			!math.IsNaN(seconds) && !math.IsInf(seconds, 0) && seconds > 0 {
			return time.Duration(seconds * float64(time.Second))
		}
	}
	return 3 * time.Second
}

// OpenCard returns `(item id, error)` for an OPEN attention card on sessionID.
//
// An open card is a refusal, not a report: restarting a session waiting on an
// operator discards the question. An unreadable store is a refusal too.
func OpenCard(ctx context.Context, sessionID, endpoint string) (string, error) {
	items, err := notifygate.StoreItems(ctx, StoreURL(endpoint), StoreTimeout())
	if err != nil {
		return "", err
	}
	for _, item := range items {
		producer := stringField(item, "producer_id")
		if producer == "" {
			producer = stringField(item, "session_id")
		}
		if producer == "" {
			continue
		}
		// A PREFIX, not equality: --session is an 8-char handle while producer_id
		// is a full uuid.
		if producer == sessionID || strings.HasPrefix(producer, sessionID) {
			if id := stringField(item, "item_id"); id != "" {
				return id, nil
			}
			return stringField(item, "id"), nil
		}
	}
	return "", nil
}

func stringField(item notifygate.Item, key string) string {
	value, ok := item[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// DeathsFromLedger counts how many times sessionID has already been resumed.
//
// A missing or unreadable ledger returns 0 — the recoverable direction (resume
// headless). A resume keeps the same session id, so the chain is counted by
// `resumed_from`, prefix-matched because a manager holds the 8-char handle.
func DeathsFromLedger(sessionID, endpoint string) int {
	// Resolve through StoreURL first: ReadSpawnLedger's own base ignores
	// $ATTENTION_STORE_URL, so passing the raw endpoint would read localhost when
	// the env var points elsewhere and under-count resumes.
	ledger := pkg.ReadSpawnLedger(StoreURL(endpoint), 15*time.Second, io.Discard, nil)
	count := 0
	for _, record := range ledger {
		rf := ""
		if value, ok := record["resumed_from"]; ok && value != nil {
			rf = fmt.Sprint(value)
		}
		if rf != "" && strings.HasPrefix(rf, sessionID) {
			count++
		}
	}
	return count
}

// Effects are the manager-owned actions Heal runs through. Injecting them lets a
// test assert "exactly one headless resume, and the session id unchanged".
type Effects struct {
	SpawnHeadless    func(sessionID string)
	SpawnInteractive func(task string) (pane string, err error)
	SetTaskMode      func(task, mode string)
	PostCard         func(text, jump string)
	JumpLink         func(pane string) string
}

// Heal runs the action Decide names, through the injected effects, and returns the
// action taken.
func Heal(sessionID, task string, kind Kind, deaths int, fx Effects) (Action, error) {
	action := Action(Decide(string(kind), deaths))
	switch action {
	case ActionResumeHeadless:
		if fx.SpawnHeadless != nil {
			fx.SpawnHeadless(sessionID)
		}
		return action, nil
	case ActionReopenInteractive:
		if fx.SetTaskMode != nil {
			fx.SetTaskMode(task, "interactive")
		}
		pane := ""
		var err error
		if fx.SpawnInteractive != nil {
			pane, err = fx.SpawnInteractive(task)
		}
		if err != nil {
			// Never leave the task saying interactive with no tab behind it.
			if fx.SetTaskMode != nil {
				fx.SetTaskMode(task, "headless")
			}
			safePostCard(fx, fmt.Sprintf(
				"%s died twice with a closed permission channel — the interactive reopen FAILED; mode restored to headless",
				task), "")
			return action, err
		}
		jump := ""
		if fx.JumpLink != nil {
			jump = fx.JumpLink(pane)
		}
		safePostCard(fx, fmt.Sprintf(
			"%s died twice with a closed permission channel — reopened as an interactive tab",
			task), jump)
		return action, nil
	default:
		safePostCard(fx, fmt.Sprintf(
			"%s is STUCK (%s) and past the heal ladder — no resume attempted",
			task, kind), "")
		return action, nil
	}
}

func safePostCard(fx Effects, text, jump string) {
	if fx.PostCard == nil {
		return
	}
	defer func() { _ = recover() }()
	fx.PostCard(text, jump)
}

// Deps are the CLI's injectable readers (nil uses the real store).
type Deps struct {
	OpenCard func(ctx context.Context, sessionID, endpoint string) (string, error)
	Deaths   func(sessionID, endpoint string) int
}

// Run is the CLI entry point for `claude-wrapper stuck-heal`.
func Run(argv []string, out, errOut io.Writer, deps Deps) int {
	if deps.OpenCard == nil {
		deps.OpenCard = OpenCard
	}
	if deps.Deaths == nil {
		deps.Deaths = DeathsFromLedger
	}
	parsed, err := parseArgs(argv)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 2
	}
	if parsed.ledgerDir != "" {
		fmt.Fprintln(errOut,
			"warning: --ledger-dir is accepted and IGNORED — the ledger is read from the "+
				"session-ledger endpoint; use --endpoint to point at the store")
	}
	session := strings.TrimSpace(parsed.session)
	if len(session) < 8 {
		fmt.Fprintln(errOut, "--session must be at least 8 characters of the session id")
		return 2
	}
	card, storeErr := deps.OpenCard(context.Background(), session, parsed.endpoint)
	if storeErr != nil {
		fmt.Fprintln(out, RefusalStoreUnreachable)
		fmt.Fprintf(out,
			"%s: the attention store could not be read (%v) -- restart refused rather than cleared\n",
			session, storeErr)
		return 1
	}
	if card != "" {
		fmt.Fprintln(out, RefusalOpenCard)
		fmt.Fprintf(out,
			"%s: open operator card %s -- restart refused, the session is waiting on a person\n",
			session, card)
		return 1
	}
	deaths := deps.Deaths(session, parsed.endpoint)
	action := Decide(parsed.kind, deaths)
	fmt.Fprintf(out, "HEAL %s [%s] task=%s resumes=%d -> %s\n",
		session, parsed.kind, pyRepr(parsed.task), deaths, action)
	return 0
}

type parsedArgs struct {
	session   string
	task      string
	kind      string
	endpoint  string
	ledgerDir string
}

func parseArgs(argv []string) (parsedArgs, error) {
	ctx := context.Background()
	var p parsedArgs
	seen := map[string]bool{}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		name, value, hasValue := arg, "", false
		if eq := strings.IndexByte(arg, '='); eq >= 0 && strings.HasPrefix(arg, "--") {
			name, value, hasValue = arg[:eq], arg[eq+1:], true
		}
		switch name {
		case "--session", "--task", "--kind", "--endpoint", "--ledger-dir":
			if !hasValue {
				if index+1 >= len(argv) || strings.HasPrefix(argv[index+1], "--") {
					return p, errors.Errorf(ctx, "argument %s: expected one argument", name)
				}
				index++
				value = argv[index]
			}
			switch name {
			case "--session":
				p.session = value
			case "--task":
				p.task = value
			case "--kind":
				p.kind = value
			case "--endpoint":
				p.endpoint = value
			case "--ledger-dir":
				p.ledgerDir = value
			}
			seen[name] = true
		default:
			return p, errors.Errorf(ctx, "unrecognized arguments: %s", arg)
		}
	}
	for _, required := range []string{"--session", "--task", "--kind"} {
		if !seen[required] {
			return p, errors.Errorf(ctx, "the following arguments are required: %s", required)
		}
	}
	valid := false
	for _, choice := range KindChoices {
		if string(choice) == p.kind {
			valid = true
			break
		}
	}
	if !valid {
		return p, errors.Errorf(ctx, "argument --kind: invalid choice: '%s' (choose from %s)",
			p.kind, strings.Join(quoteAll(KindChoices), ", "))
	}
	return p, nil
}

func quoteAll(values []Kind) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = "'" + string(v) + "'"
	}
	return out
}

// pyRepr formats a string as Python's repr does, for the `task='...'` echo.
func pyRepr(s string) string {
	quote := byte('\'')
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r == rune(quote) {
				b.WriteByte('\\')
				b.WriteRune(r)
			} else if !unicode.IsPrint(r) {
				switch {
				case r < 0x100:
					fmt.Fprintf(&b, `\x%02x`, r)
				case r < 0x10000:
					fmt.Fprintf(&b, `\u%04x`, r)
				default:
					fmt.Fprintf(&b, `\U%08x`, r)
				}
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte(quote)
	return b.String()
}
