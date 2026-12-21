// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package standingpermission

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// itemIDPattern matches the item id `attention-ask post` prints.
var itemIDPattern = regexp.MustCompile(`ITEM_ID:\s*([0-9a-f]{32})`)

// requestArgs is the `request` verb's parsed arguments.
type requestArgs struct {
	key        string
	tool       string
	input      string
	action     string
	producerID string
	expiresAt  string
	resume     string
	wait       int
}

// checkArgs is the `check` verb's parsed arguments.
type checkArgs struct {
	key   string
	tool  string
	input string
}

// runRequest is the `request` verb: post one card, then store the grant on a standing yes.
func (r *runner) runRequest(ctx context.Context, argv []string) int {
	flags, ok := parseFlags("request", argv, []flagSpec{
		{name: "key", required: true},
		{name: "tool", required: true},
		{name: "input", required: true},
		{name: "action"},
		{name: "producer-id"},
		{name: "expires-at"},
		{name: "wait", isInt: true},
		{name: "resume"},
	}, r.errOut)
	if !ok {
		return ExitRefused
	}
	args := requestArgs{
		key:        flags.str("key"),
		tool:       flags.str("tool"),
		input:      flags.str("input"),
		action:     flags.str("action"),
		producerID: flags.str("producer-id"),
		expiresAt:  flags.str("expires-at"),
		resume:     flags.str("resume"),
		wait:       flags.int("wait"),
	}
	return r.cmdRequest(ctx, args)
}

// cmdRequest is the Python's `cmd_request`.
func (r *runner) cmdRequest(ctx context.Context, args requestArgs) int {
	if !pkg.StandingPermissionKeyValid(args.key) {
		return r.fail("REFUSED: "+pyRepr(args.key)+" is not a valid permission key — one lowercase "+
			"path segment, [a-z0-9._-].", ExitRefused)
	}
	verdict := r.classify(args.tool, args.input)
	if verdict.Tier == "operator" {
		form := verdictFormOrOperatorOnly(verdict)
		return r.fail(fmt.Sprintf(
			"REFUSED: operator-only form: %s — a standing grant never covers %s, and nothing was written. (%s)",
			form, form, verdict.Reason), ExitRefused)
	}
	// Ask-once ACROSS sessions: a live grant for this exact call means no new card.
	if existingCard := r.existingGrantCard(ctx, args); existingCard != "" {
		fmt.Fprintf(r.out, "GRANTED: %s card=%s (existing)\n", args.key, existingCard)
		return ExitGranted
	}
	action := args.action
	if action == "" {
		action = args.tool + ": " + args.input
	}
	itemID, code, ok := r.obtainCard(ctx, args, action)
	if !ok {
		return code
	}
	return r.awaitAnswer(ctx, args, action, verdict.Form, itemID)
}

// existingGrantCard returns the card id of a live grant for this exact call, or "".
func (r *runner) existingGrantCard(ctx context.Context, args requestArgs) string {
	existing := r.loadGrant(args.key)
	if existing == nil {
		return ""
	}
	tool, toolIsString := existing["tool"].(string)
	input, inputIsString := existing["input"].(string)
	if !toolIsString || tool != args.tool || !inputIsString || input != args.input {
		return ""
	}
	if r.verifyProvenance(ctx, existing) != "" {
		return ""
	}
	return pyStr(existing["card_id"])
}

// obtainCard posts the standing card (or resumes an existing one) and returns its item id.
func (r *runner) obtainCard(ctx context.Context, args requestArgs, action string) (string, int, bool) {
	if args.resume != "" {
		fmt.Fprintf(r.out, "RESUMED: %s card=%s\n", args.key, args.resume)
		return args.resume, 0, true
	}
	payload := fmt.Sprintf(
		"Standing permission for `%s`: %s. Answer `%s` to let this session act on it without "+
			"re-asking; `%s` keeps today's gate.",
		args.key, action, StandingOption, DeclineOption)
	postArgs := []string{"post", "--dedup-key", "standing-" + args.key}
	if args.producerID != "" {
		postArgs = append(postArgs, "--producer-id", args.producerID)
	}
	if args.expiresAt != "" {
		postArgs = append(postArgs, "--expires-at", args.expiresAt)
	}
	postArgs = append(postArgs,
		"--payload", payload,
		"--option", StandingOption,
		"--option", DeclineOption,
		"--recommend", StandingOption,
	)
	res := r.exec(ctx, 0, r.askBin(), postArgs...)
	if res.Err != nil {
		return "", r.fail("FAILED: post did not run: "+res.Err.Error(), ExitRefused), false
	}
	if res.ExitCode != 0 {
		return "", r.fail(postFailureMessage(res), res.ExitCode), false
	}
	match := itemIDPattern.FindStringSubmatch(res.Stdout)
	if match == nil {
		return "", r.fail("FAILED: post printed no item id — "+strings.TrimSpace(res.Stdout), ExitRefused), false
	}
	fmt.Fprintf(r.out, "POSTED: %s card=%s\n", args.key, match[1])
	return match[1], 0, true
}

// postFailureMessage is the refusal text a failed post printed.
func postFailureMessage(res ExecResult) string {
	message := res.Stdout
	if message == "" {
		message = res.Stderr
	}
	if message == "" {
		message = "REFUSED: post failed"
	}
	return strings.TrimSpace(message)
}

// awaitAnswer polls the card until it settles or the wait budget runs out.
func (r *runner) awaitAnswer(ctx context.Context, args requestArgs, action string, form *string, itemID string) int {
	deadline := r.now().Add(time.Duration(maxInt(args.wait, 0)) * time.Second)
	for {
		terminal, line := r.pollOnce(ctx, itemID)
		switch terminal {
		case "ANSWERED":
			return r.handleAnswered(args, action, form, itemID, line)
		case "OPEN":
			if !r.now().Before(deadline) {
				fmt.Fprintf(r.out, "PENDING: %s\n", itemID)
				return ExitPending
			}
			r.sleep(2 * time.Second)
		default:
			// DECLINED / HIDDEN / NOT_OPERATOR_ANSWERED / FAILED — the gate is not
			// released, and saying so is not the same as saying the request failed.
			fmt.Fprintf(r.out, "NOT-GRANTED: %s\n", line)
			return ExitNotGranted
		}
	}
}

// handleAnswered stores the grant on a standing yes, or reports the decline.
func (r *runner) handleAnswered(args requestArgs, action string, form *string, itemID, line string) int {
	if answerValue(line) != StandingOption {
		fmt.Fprintf(r.out, "DECLINED: %s\n", line)
		return ExitNotGranted
	}
	grant := grantRecord{
		Key:       args.key,
		Tool:      args.tool,
		Input:     args.input,
		Action:    action,
		Form:      form,
		CardID:    itemID,
		GrantedAt: r.now().Format("2006-01-02T15:04:05-0700"),
		GrantedBy: "operator",
	}
	if err := r.writeGrant(args.key, grant); err != nil {
		return r.fail("FAILED: could not write grant: "+err.Error(), ExitRefused)
	}
	fmt.Fprintf(r.out, "GRANTED: %s card=%s\n", args.key, itemID)
	return ExitGranted
}

// runCheck is the `check` verb.
func (r *runner) runCheck(ctx context.Context, argv []string) int {
	flags, ok := parseFlags("check", argv, []flagSpec{
		{name: "key", required: true},
		{name: "tool", required: true},
		{name: "input", required: true},
	}, r.errOut)
	if !ok {
		return ExitRefused
	}
	return r.cmdCheck(ctx, checkArgs{
		key:   flags.str("key"),
		tool:  flags.str("tool"),
		input: flags.str("input"),
	})
}

// cmdCheck is the Python's `cmd_check`.
func (r *runner) cmdCheck(ctx context.Context, args checkArgs) int {
	if !pkg.StandingPermissionKeyValid(args.key) {
		return r.fail("REFUSED: "+pyRepr(args.key)+" is not a valid permission key.", ExitRefused)
	}
	grant := r.loadGrant(args.key)
	if grant == nil {
		fmt.Fprintln(r.out, "NOT-GRANTED: no usable store entry for "+args.key)
		return ExitNotGranted
	}
	// Provenance before anything else: a store file is writable by anyone, so the
	// card is re-read. A hand-written entry cannot pass this.
	if reason := r.verifyProvenance(ctx, grant); reason != "" {
		fmt.Fprintln(r.out, "NOT-GRANTED: "+reason+" — a store file alone is not an operator answer")
		return ExitNotGranted
	}
	// The operator-only guard runs on the LIVE call, after the provenance read: it
	// is the safety control, and a store file must never be able to skip it.
	verdict := r.classify(args.tool, args.input)
	if verdict.Tier == "operator" {
		fmt.Fprintln(r.out, "REFUSED: operator-only form: "+verdictFormOrOperatorOnly(verdict)+
			" — the stored grant does not cover it")
		return ExitNotGranted
	}
	// Call scoping: a grant is for ONE tool+input pair, not for the key's name alone.
	storedTool, toolIsString := grant["tool"].(string)
	storedInput, inputIsString := grant["input"].(string)
	if !toolIsString || storedTool != args.tool ||
		!inputIsString || !grantInputMatches(storedInput, args.tool, args.input) {
		fmt.Fprintf(r.out, "NOT-GRANTED: the stored grant is for %s / %s, not this call\n",
			pyReprAny(grant["tool"]), pyReprAny(grant["input"]))
		return ExitNotGranted
	}
	fmt.Fprintf(r.out, "GRANTED: %s card=%s granted=%s\n",
		args.key, pyStr(grant["card_id"]), pyStr(grant["granted_at"]))
	return ExitGranted
}

// grantInputMatches mirrors the Python CLI's `grant_input_matches`: Bash by scope,
// every other tool exact.
func grantInputMatches(stored, tool, live string) bool {
	if tool == "Bash" {
		return pkg.BashScopeMatches(stored, live)
	}
	return stored == live
}

// pollOnce polls the card and returns its terminal and the line it printed.
func (r *runner) pollOnce(ctx context.Context, itemID string) (string, string) {
	res := r.exec(ctx, pollTimeout, r.askBin(), "poll", itemID)
	if res.Err != nil {
		return "FAILED", "FAILED: poll did not run: " + res.Err.Error()
	}
	text := res.Stdout
	if text == "" {
		text = res.Stderr
	}
	text = strings.TrimSpace(text)
	line := "FAILED: poll returned nothing"
	if text != "" {
		line = firstLine(text)
	}
	terminal := line
	if index := strings.IndexByte(terminal, ':'); index >= 0 {
		terminal = terminal[:index]
	}
	return strings.TrimSpace(terminal), line
}

// firstLine returns the first line of text with a trailing CR trimmed.
func firstLine(text string) string {
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = text[:index]
	}
	return strings.TrimSuffix(text, "\r")
}

// answerValue extracts the option text out of an `ANSWERED:` line.
//
// `attention-ask` renders a stored answer as `<kind>: <value>` — an option answer
// reads `ANSWERED: option: yes, standing` — so the value is after the kind prefix,
// not after the terminal.
func answerValue(line string) string {
	rest := ""
	if index := strings.IndexByte(line, ':'); index >= 0 {
		rest = strings.TrimSpace(line[index+1:])
	}
	for _, kind := range []string{"option", "text", "skip"} {
		prefix := kind + ": "
		if strings.HasPrefix(rest, prefix) {
			return strings.TrimSpace(rest[len(prefix):])
		}
		if rest == kind {
			return ""
		}
	}
	return rest
}

// verifyProvenance returns why the stored card does not prove an operator answer, or
// "" when it does.
//
// A store file is a local fact anything can write, so the file alone is not evidence
// that the operator ever answered. The card is: only `ANSWERED:` with the standing
// option releases a gate, and `attention-ask poll` is the authority on that. An
// unreachable store is a refusal, never a pass.
func (r *runner) verifyProvenance(ctx context.Context, grant map[string]any) string {
	cardID, _ := grant["card_id"].(string)
	if cardID == "" {
		return "no card id"
	}
	terminal, line := r.pollOnce(ctx, cardID)
	if terminal != "ANSWERED" {
		return fmt.Sprintf("card %s reads %s", cardID, terminal)
	}
	answer := answerValue(line)
	if answer != StandingOption {
		return fmt.Sprintf("card %s answered %s, not %s",
			cardID, pyRepr(answer), pyRepr(StandingOption))
	}
	return ""
}

// verdictFormOrOperatorOnly returns the verdict's form, or the operator-only label.
func verdictFormOrOperatorOnly(verdict permissiontier.Verdict) string {
	if verdict.Form != nil && *verdict.Form != "" {
		return *verdict.Form
	}
	return "operator-only"
}
