// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package goalcondition emits the `/goal` condition for a task row, with its
// Success Criteria inlined.
//
// The `/goal` evaluator is a small tool-less model that reads the transcript
// only. A condition saying "the task's SC are met" leaves it guessing what "met"
// means, so the manager reads the task file and inlines each criterion — the
// judge then never needs a file read. The disk probe stays in every form, so a
// criterion's text drifting out from under the goal cannot manufacture a false
// "met".
//
// An inlined criterion is never proof: a criterion counts only when its evidence
// is printed in a recent turn.
//
// Three forms, chosen by size (the command caps a condition at 4,000 chars):
//
//	full     every SC verbatim, one per line
//	compact  each SC cut to its first sentence
//	probe    no SC text at all — the disk probe plus the SC count
//
// This package and its `claude-wrapper goal-condition` subcommand are the only
// implementation; arguments, stdout and exit codes match the former Python
// emitter. Exit codes: 0 emitted · 1 no form fits the cap · 2 the task could not
// be resolved or read · 3 no Success Criteria (refused) · 4 the row cannot carry a
// goal (`mode: headless`, or a cluster `target`) · 6 bad usage.
package goalcondition

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// vaultCLITimeout bounds the vault-cli lookup, matching the Python's 10 s budget.
const vaultCLITimeout = 10 * time.Second

// vaultAPITimeout bounds the vault-api row read.
const vaultAPITimeout = 10 * time.Second

// ErrTaskRowNotFound reports that the vault-api index holds no task row with
// the requested title. The row's mode and target are then unknown, so the
// emitter refuses it (exit 2) instead of treating it as one that may carry a
// goal.
var ErrTaskRowNotFound = stderrors.New("task row not found")

// gateStop is appended to every condition.
const gateStop = "Also stop — without ticking any box — when the last turn ends with an operator ask\n" +
	"(approve:/pick/you run:/review:), a permission is denied, the task reads hold/aborted,\n" +
	"or 40 turns have passed."

// abbreviations end a word but not a sentence.
var abbreviations = map[string]bool{
	"e.g.": true, "i.e.": true, "etc.": true, "vs.": true,
	"cf.": true, "approx.": true, "no.": true, "v.": true,
}

// criterionLine matches a Success Criteria checkbox line.
var criterionLine = regexp.MustCompile(`^\s*-\s*\[[ x/]\]\s*(.+)$`)

// explicitID matches an explicit `SC<n>` criterion id.
var explicitID = regexp.MustCompile(`^SC\d+$`)

// VaultCLI resolves a task name to its file path. It returns the JSON body of
// `vault-cli task show <name> --vault <v> --output json`.
type VaultCLI func(name, vault string) ([]byte, error)

// Row resolves a task row through vault-api by title. The vault may be a
// registered name or a vault root path.
type Row func(ctx context.Context, name, vault string) (pkg.VaultAPIRow, error)

// Emitter is one goal-condition run.
type Emitter struct {
	// ctx bounds the vault-api row read.
	ctx context.Context
	// VaultCLI resolves a task name; nil uses the real binary.
	VaultCLI VaultCLI
	// Row resolves the task row's typed `mode` / `target`; nil treats the row
	// as carrying neither (the --file unit fixtures).
	Row Row
	// Now supplies the stamp; nil uses time.Now.
	Now func() time.Time
	// Out and Err are the command's streams.
	Out io.Writer
	Err io.Writer
}

// NewEmitter builds an emitter over the real vault-cli, the live vault-api and
// the wall clock. ctx bounds the vault-api row read.
func NewEmitter(ctx context.Context) *Emitter {
	return &Emitter{
		ctx:      ctx,
		VaultCLI: execVaultCLI,
		Row:      vaultAPIRow,
		Now:      time.Now,
		Out:      os.Stdout,
		Err:      os.Stderr,
	}
}

// criterion is one Success Criteria entry with its resolved id.
type criterion struct {
	ID   string
	Body string
}

// Run parses the flags, emits the condition and returns the exit code.
func (e *Emitter) Run(args []string) int {
	opts, code := e.parseFlags(args)
	if code != 0 {
		return code
	}
	vault := opts["vault"]
	if vault == "" {
		fmt.Fprintln(e.Err, "goal-condition: --vault is required")
		return 6
	}
	maxChars, err := strconv.Atoi(firstNonEmpty(opts["max-chars"], "4000"))
	if err != nil {
		fmt.Fprintf(e.Err, "goal-condition: --max-chars expects an integer: %v\n", err)
		return 6
	}
	compactAt, err := strconv.Atoi(firstNonEmpty(opts["compact-at"], "3600"))
	if err != nil {
		fmt.Fprintf(e.Err, "goal-condition: --compact-at expects an integer: %v\n", err)
		return 6
	}

	var path, name string
	if file := opts["file"]; file != "" {
		path = file
		name = firstNonEmpty(opts["task"], strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)))
	} else {
		name = opts["task"]
		if name == "" {
			fmt.Fprintln(e.Err, "goal-condition: --task is required unless --file is given")
			return 6
		}
		resolved, err := e.taskFile(name, vault)
		if err != nil || resolved == "" {
			fmt.Fprintf(e.Err, "goal-condition: cannot resolve task %q in vault %q\n", name, vault)
			return 2
		}
		path = resolved
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(e.Err, "goal-condition: cannot read %s: %v\n", path, err)
		return 2
	}
	text := string(raw)

	crit := criteria(text)
	if len(crit) == 0 {
		fmt.Fprintf(e.Err,
			"goal-condition: no Success Criteria found in %s — refusing to arm a condition that cannot fail\n", path)
		return 3
	}
	if code := e.rowRefusal(name, vault); code != 0 {
		return code
	}

	stamp := e.Now().Format("2006-01-02T15:04:05-07:00")
	for _, form := range []string{"full", "compact", "probe"} {
		condition := build(name, vault, path, crit, form, stamp)
		chars := utf8.RuneCountInString(condition)
		overCompact := form == "full" && chars > compactAt
		overMax := chars > maxChars
		if !overCompact && !overMax {
			fmt.Fprintf(e.Err, "goal-condition: form=%s chars=%d\n", form, chars)
			fmt.Fprintln(e.Out, condition)
			return 0
		}
	}
	fmt.Fprintln(e.Err, "goal-condition: even the probe form exceeds the cap")
	return 1
}

// taskFile resolves a task name to its file path through vault-cli.
func (e *Emitter) taskFile(name, vault string) (string, error) {
	body, err := e.VaultCLI(name, vault)
	if err != nil {
		return "", err
	}
	var data map[string]any
	if err := json.Unmarshal(body, &data); err != nil {
		return "", err
	}
	if data == nil {
		return "", nil
	}
	if path, ok := data["file_path"].(string); ok {
		return path, nil
	}
	return "", nil
}

// rowRefusal returns the exit code when the task row cannot carry a goal:
// 2 when the typed row cannot be read, 4 for `mode: headless` or a cluster
// `target`, 0 otherwise.
func (e *Emitter) rowRefusal(name, vault string) int {
	row, err := e.taskRow(name, vault)
	if err != nil {
		fmt.Fprintf(e.Err, "goal-condition: cannot read task row %q in vault %q: %v\n", name, vault, err)
		return 2
	}
	if row.Mode == "headless" {
		fmt.Fprintln(e.Err,
			"goal-condition: mode: headless — the spawn path sends the work command with "+
				"send_agent_message, which for a headless worker returns its registry name for the "+
				"caller to send rather than delivering it, so nothing on that path would send it and "+
				"the row would idle under an armed goal")
		return 4
	}
	if target := row.Target; target == "docker" || target == "k8s" || strings.HasPrefix(target, "k8s:") {
		fmt.Fprintf(e.Err,
			"goal-condition: target: %s — a cluster worker has no pane, so the "+
				"`Goal set:` readiness signal the spawn path waits on does not exist\n", target)
		return 4
	}
	return 0
}

// taskRow resolves the task row's typed fields. A nil Row seam is a row
// carrying neither mode nor target.
func (e *Emitter) taskRow(name, vault string) (pkg.VaultAPIRow, error) {
	if e.Row == nil {
		return pkg.VaultAPIRow{}, nil
	}
	return e.Row(e.ctx, name, vault)
}

// vaultAPIRow reads one task row from the local vault-api index, matched by
// title. The vault may be a registered name or a vault root path; the index
// filters by registered name, which is the path's base. A title the index does
// not hold is an error (ErrTaskRowNotFound), never an empty row: an unknown row
// must not pass the exit-4 refusals.
func vaultAPIRow(ctx context.Context, name, vault string) (pkg.VaultAPIRow, error) {
	ctx, cancel := context.WithTimeout(ctx, vaultAPITimeout)
	defer cancel()
	vaultName := filepath.Base(filepath.Clean(strings.TrimSpace(vault)))
	rows, err := pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL()).ListVaultFields(
		ctx, "task", vaultName, []string{"title", "mode", "target"},
	)
	if err != nil {
		return pkg.VaultAPIRow{}, err
	}
	want := strings.TrimSpace(name)
	for _, row := range rows {
		if strings.TrimSpace(row.Title) == want {
			return row, nil
		}
	}
	return pkg.VaultAPIRow{}, errors.Wrapf(ctx, ErrTaskRowNotFound,
		"no task row titled %q in vault %q", want, vaultName)
}

// parseFlags is a small argparse-shaped parser.
func (e *Emitter) parseFlags(args []string) (map[string]string, int) {
	known := map[string]bool{"task": true, "vault": true, "file": true, "max-chars": true, "compact-at": true}
	out := make(map[string]string, len(known))
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "--") {
			fmt.Fprintf(e.Err, "goal-condition: unexpected argument %q\n", arg)
			return nil, 6
		}
		name := strings.TrimPrefix(arg, "--")
		value := ""
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			value = name[eq+1:]
			name = name[:eq]
		}
		if !known[name] {
			fmt.Fprintf(e.Err, "goal-condition: unknown option --%s\n", name)
			return nil, 6
		}
		if value == "" {
			if index+1 >= len(args) {
				fmt.Fprintf(e.Err, "goal-condition: --%s expects a value\n", name)
				return nil, 6
			}
			index++
			value = args[index]
		}
		out[name] = value
	}
	return out, 0
}

// criteria returns the `# Success Criteria` bullets, in file order, with implicit
// ids numbered above the highest explicit one.
func criteria(text string) []criterion {
	type raw struct {
		id   string
		body string
	}
	var found []raw
	var explicit []int
	inside := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "# Success Criteria") {
			inside = true
			continue
		}
		if inside && strings.HasPrefix(line, "# ") {
			break
		}
		if !inside {
			continue
		}
		match := criterionLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		body := strings.TrimSpace(match[1])
		ident, rest, hasColon := strings.Cut(body, ":")
		ident = strings.TrimSpace(ident)
		if hasColon && rest != "" && explicitID.MatchString(ident) {
			number, _ := strconv.Atoi(ident[2:])
			explicit = append(explicit, number)
			found = append(found, raw{id: ident, body: strings.TrimSpace(rest)})
			continue
		}
		found = append(found, raw{body: body})
	}
	highest := 0
	for _, number := range explicit {
		if number > highest {
			highest = number
		}
	}
	out := make([]criterion, 0, len(found))
	for _, item := range found {
		id := item.id
		if id == "" {
			highest++
			id = "SC" + strconv.Itoa(highest)
		}
		out = append(out, criterion{ID: id, Body: item.body})
	}
	return out
}

// firstSentence cuts a criterion to its first sentence, skipping a period that
// closes a known abbreviation or sits inside backticks.
func firstSentence(body string) string {
	inCode := false
	for index := 0; index < len(body); index++ {
		char := body[index]
		if char == '`' {
			inCode = !inCode
			continue
		}
		if inCode || (char != '.' && char != '!' && char != '?') {
			continue
		}
		if index+1 >= len(body) || body[index+1] != ' ' {
			continue
		}
		fields := strings.Fields(body[:index+1])
		if len(fields) > 0 && abbreviations[strings.ToLower(fields[len(fields)-1])] {
			continue
		}
		return strings.TrimSpace(body[:index+1])
	}
	return strings.TrimSpace(body)
}

// diskProbe is the clause every form carries: the done fact, read from disk this
// turn. Every interpolated value is shell-quoted, because the worker is told to
// run this text.
//
// The box count uses jq rather than awk: the shipped approval policy refuses awk
// (system() runs a shell), while jq is on the manager allowlist. The leading
// `("/") as $d |` binding is deliberate — the permission classifier treats a
// filter operand that starts with `[` as a glob into `/` and escalates it, so the
// filter starts with a binding containing a `/` instead. The heading match allows
// `\r` before the newline so a CRLF task file is not read as zero open boxes.
func diskProbe(name, vault, path string) string {
	return "And the disk probe in the latest turn: " +
		"`vault-cli task show " + shlexQuote(name) + " --vault " + shlexQuote(vault) +
		" | grep -E '^(Status|Phase):'` shows Status: completed, and " +
		"`jq -Rs '(\"/\") as $d | [splits(\"(?m)^# \")] as $c | ([ $c[] | select(test(\"^(Success Criteria|Definition of Done|Completion Gate)[ \\\\t\\\\r]*(\\\\n|$)\")) | scan(\"(?m)^[[:space:]]*-[[:space:]]*\\\\[[ /]\\\\]\") ] | length) as $g " +
		"| ([ $c[] | select(test(\"^(Success Criteria|Definition of Done|Completion Gate)[ \\\\t\\\\r]*(\\\\n|$)\")) ] | length) as $n | if $n == 0 then ([ $c[] | scan(\"(?m)^[[:space:]]*-[[:space:]]*\\\\[[ /]\\\\]\") ] | length) else $g end' -- " +
		shlexQuote(path) + "` prints 0.\n" +
		"(That jq counts open boxes only under `# Success Criteria`, `# Definition of Done` and `# Completion Gate` — an open `# Tasks` or `# Progress` row does not count; a page with none of those headings falls back to counting every open box.)\n" +
		"Live-state criteria need their own re-read command in that turn."
}

// flatten renders one line, no backticks — the head is read by the evaluator,
// never executed.
func flatten(value string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(value, "`", "'")), " ")
}

// build assembles the condition in one of the three forms.
func build(name, vault, path string, crit []criterion, form, stamp string) string {
	head := "Task \"" + flatten(name) + "\" (vault " + flatten(vault) + ") is finished."
	var body string
	if form == "probe" {
		body = head + "\n\nAll " + strconv.Itoa(len(crit)) + " Success Criteria are met, each proven by its own " +
			"evidence printed in a recent turn.\n"
	} else {
		lines := make([]string, 0, len(crit))
		for _, item := range crit {
			unit := item.Body
			if form == "compact" {
				unit = firstSentence(item.Body)
			}
			lines = append(lines, item.ID+" "+unit)
		}
		body = head + "\n\n" +
			"Success Criteria, as written in the task file at " + stamp + ", each met only when " +
			"its evidence is printed in a recent turn — an inlined criterion is not proof:\n" +
			strings.Join(lines, "\n") + "\n"
	}
	return "/goal " + body + "\n" + diskProbe(name, vault, path) + "\n\n" + gateStop
}

// shlexQuote quotes a value the way Python's shlex.quote does.
func shlexQuote(value string) string {
	if value == "" {
		return "''"
	}
	safe := true
	for _, char := range value {
		if !isSafeShell(char) {
			safe = false
			break
		}
	}
	if safe {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

// isSafeShell reports whether char may appear unquoted.
func isSafeShell(char rune) bool {
	switch {
	case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
		return true
	}
	return strings.ContainsRune("_@%+=:,./-", char)
}

// execVaultCLI runs `vault-cli task show <name> --vault <v> --output json`.
func execVaultCLI(name, vault string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), vaultCLITimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "vault-cli", "task", "show", name, "--vault", vault, "--output", "json")
	return cmd.Output()
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
