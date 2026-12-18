// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package rounddetectors is the Go port of `scripts/round-detectors.py`: the
// round's SC1 (parked ask with no live card) and SC2 (ownerless blocked row
// routes to the subject's manager) detectors, batched into one call.
package rounddetectors

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/blockedrowrouting"
	"github.com/bborbe/claude-supervisor/pkg/closergatelint"
	"github.com/bborbe/claude-supervisor/pkg/escalationmanager"
)

const programName = "round-detectors.py"

const usageLine = "usage: round-detectors.py [-h] [--stdin] [--document DOCUMENT] [--store STORE]\n" +
	"                          [--fixture FIXTURE]\n"

const helpText = usageLine + "\n" +
	"round-detectors — the round's SC1 and SC2 detectors, batched into one call.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help           show this help message and exit\n" +
	"  --stdin              read the round's session map from stdin\n" +
	"  --document DOCUMENT  read the session map from a file\n" +
	"  --store STORE        attention store base URL\n" +
	"  --fixture FIXTURE    read store items from a JSON file\n"

// Ask-card verdicts.
const (
	NoCard  = "NO-CARD"
	Card    = "CARD"
	Unknown = "UNKNOWN"
)

var (
	waitingVerbRE  = regexp.MustCompile(`(?i)^(?:pick\b|review:|approve:|you\s+run:)`)
	closerPrefixRE = regexp.MustCompile(`(?i)^\s*(?:\*\*)?\s*👤\s*You:\s*(?:\*\*)?`)
)

// ManagerResult is one title's routing resolution.
type ManagerResult struct {
	Manager string
	Source  string
}

// Deps are the injected external reads.
type Deps struct {
	TranscriptPath func(sessionID string) string
	ResolveMany    func(ctx context.Context, titles []string) (map[string]ManagerResult, error)
	AskCard        func(ctx context.Context, closer, session, fixture, store string) (verdict, detail string, ok bool)
}

// DefaultDeps wires the production reads.
func DefaultDeps() Deps {
	return Deps{
		TranscriptPath: defaultTranscriptPath,
		ResolveMany: func(ctx context.Context, titles []string) (map[string]ManagerResult, error) {
			resolved, err := escalationmanager.ResolveMany(ctx, escalationmanager.DefaultInputs(ctx), titles)
			if err != nil {
				return nil, err
			}
			out := make(map[string]ManagerResult, len(resolved))
			for title, result := range resolved {
				out[title] = ManagerResult{Manager: result.Manager, Source: string(result.Source)}
			}
			return out, nil
		},
		AskCard: defaultAskCard,
	}
}

func defaultTranscriptPath(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	projects := os.Getenv("PROJECTS_DIR")
	if projects == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		projects = filepath.Join(home, ".claude", "projects")
	}
	matches, _ := filepath.Glob(filepath.Join(projects, "*", sessionID+".jsonl"))
	for _, match := range matches {
		if _, err := os.Stat(match); err == nil { //nolint:gosec // G703: projects root is env/home; match comes from a fixed glob
			return match
		}
	}
	return ""
}

func askCardBin() string {
	if override := os.Getenv("OPERATOR_ASK_CARD_BIN"); override != "" {
		return override
	}
	if path, err := exec.LookPath("attention-controller-operator-ask-card"); err == nil {
		return path
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "attention-controller-operator-ask-card")
}

func defaultAskCard(ctx context.Context, closer, session, fixture, store string) (string, string, bool) {
	argv := []string{askCardBin(), "--closer", closer, "--session", session}
	if fixture != "" {
		argv = append(argv, "--fixture", fixture)
	} else if store != "" {
		argv = append(argv, "--store", store)
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...) //nolint:gosec // argv is the fixed operator-ask-card binary plus its arguments
	out, err := cmd.Output()
	if err != nil {
		return "", "", false
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || !strings.Contains(lines[0], "\t") {
		return "", "", false
	}
	verdict, detail, _ := strings.Cut(lines[0], "\t")
	return verdict, detail, true
}

// Row is one session's closer reading.
type Row struct {
	Session    string
	Name       string
	Task       string
	Closer     string
	Body       string
	Message    *string
	Unreadable string
}

func normalizeCloser(text string) string {
	s := html.UnescapeString(text)
	s = closerPrefixRE.ReplaceAllString(s, "")
	runes := []rune(s)
	i := 0
	for i < len(runes) && !unicode.IsLetter(runes[i]) && !unicode.IsDigit(runes[i]) && runes[i] != '_' {
		i++
	}
	return string(runes[i:])
}

func isWaitingAsk(closer string) bool {
	return waitingVerbRE.MatchString(normalizeCloser(closer))
}

func clip(text string, limit int) string {
	flat := strings.Join(strings.Fields(text), " ")
	runes := []rune(flat)
	if len(runes) <= limit {
		return flat
	}
	return string(runes[:limit-1]) + "…"
}

func sessionsOf(document any) map[string]any {
	doc, ok := document.(map[string]any)
	if !ok {
		return nil
	}
	if inner, present := doc["sessions"]; present {
		m, ok := inner.(map[string]any)
		if !ok {
			return nil
		}
		return m
	}
	return doc
}

func taskTitle(taskFile string) string {
	if taskFile == "" {
		return ""
	}
	base := filepath.Base(taskFile)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func sessionClosers(document map[string]any, deps Deps) []Row {
	sids := make([]string, 0, len(document))
	for sid := range document {
		sids = append(sids, sid)
	}
	sort.Strings(sids)
	out := []Row{}
	for _, sid := range sids {
		rec, _ := document[sid].(map[string]any)
		name, _ := rec["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			name = prefix8(sid)
		}
		taskFile, _ := rec["task_file"].(string)
		row := Row{Session: sid, Name: name, Task: taskTitle(taskFile)}
		path := deps.TranscriptPath(sid)
		if path == "" {
			row.Unreadable = "no transcript on disk"
			out = append(out, row)
			continue
		}
		_, youLine, message, hasMessage, found, scanErr := closergatelint.LastCloserScan(path)
		if scanErr != nil {
			row.Unreadable = "transcript unreadable: " + scanErr.Error()
			out = append(out, row)
			continue
		}
		if !found {
			continue
		}
		row.Closer = youLine
		row.Body = closergatelint.CloserBody(youLine)
		if hasMessage {
			row.Message = &message
		} else {
			row.Unreadable = "closer salvaged from a partial line — the block cannot be read"
		}
		out = append(out, row)
	}
	return out
}

func prefix8(s string) string {
	runes := []rune(s)
	if len(runes) <= 8 {
		return s
	}
	return string(runes[:8])
}

func routingTitles(rows []Row) []string {
	titles := []string{}
	for _, row := range rows {
		if row.Unreadable != "" {
			continue
		}
		message := ""
		if row.Message != nil {
			message = *row.Message
		}
		if !closergatelint.BlockedLineRE.MatchString(message) {
			continue
		}
		if closergatelint.OwnerNamed(row.Body, message) {
			continue
		}
		seen := false
		for _, title := range titles {
			if title == row.Task {
				seen = true
				break
			}
		}
		if !seen {
			titles = append(titles, row.Task)
		}
	}
	return titles
}

type routingPair struct {
	row    Row
	record *blockedrowrouting.Record
}

//nolint:gocognit // mirrors round-detectors.py's classification loop.
func classify(ctx context.Context, rows []Row, managers map[string]ManagerResult, fixture, store, chainError string, deps Deps) ([]RowDetail, []routingPair, []RowDetail, int) {
	noCard := []RowDetail{}
	routing := []routingPair{}
	unknown := []RowDetail{}
	carded := 0
	for _, row := range rows {
		if row.Unreadable != "" {
			unknown = append(unknown, RowDetail{row, row.Unreadable})
			continue
		}
		if isWaitingAsk(row.Closer) {
			verdict, detail, ok := deps.AskCard(ctx, row.Closer, row.Session, fixture, store)
			if !ok {
				unknown = append(unknown, RowDetail{row, "operator-ask-card unavailable"})
				continue
			}
			switch verdict {
			case NoCard:
				noCard = append(noCard, RowDetail{row, detail})
				continue
			case Card:
				carded++
				continue
			case Unknown:
				unknown = append(unknown, RowDetail{row, detail})
				continue
			}
		}
		message := ""
		if row.Message != nil {
			message = *row.Message
		}
		if !closergatelint.BlockedLineRE.MatchString(message) {
			continue
		}
		if closergatelint.OwnerNamed(row.Body, message) {
			continue
		}
		if managers == nil {
			unknown = append(unknown, RowDetail{row, fmt.Sprintf("manager chain unreadable (%s)", chainError)})
			continue
		}
		resolver := func(ctx context.Context, title string) (escalationmanager.Result, error) {
			result, ok := managers[title]
			if !ok {
				return escalationmanager.Result{}, errors.Errorf(ctx, "'%s'", title)
			}
			return escalationmanager.Result{Manager: result.Manager, Source: escalationmanager.Source(result.Source)}, nil
		}
		record, err := blockedrowrouting.Routing(ctx, row.Body, message, row.Task, resolver)
		if err != nil {
			unknown = append(unknown, RowDetail{row, fmt.Sprintf("routing failed (%v)", err)})
			continue
		}
		if record != nil {
			if strings.TrimSpace(record.Manager) == "" {
				unknown = append(unknown, RowDetail{row, "routing record names no manager"})
			} else {
				routing = append(routing, routingPair{row, record})
			}
		}
	}
	return noCard, routing, unknown, carded
}

// RowDetail pairs a row with the detail string rendered beside it.
type RowDetail struct {
	Row    Row
	Detail string
}

func render(noCard []RowDetail, routing []routingPair, unknown []RowDetail, carded, total int, chainError string) string {
	lines := []string{fmt.Sprintf(
		"DETECTORS  %d closers · no-card=%d · routing=%d · carded=%d · unknown=%d",
		total, len(noCard), len(routing), carded, len(unknown),
	)}
	lines = append(lines, "NO-CARD (parked ask, no live card in the store)")
	if len(noCard) > 0 {
		for _, item := range noCard {
			lines = append(lines, fmt.Sprintf("  %s · %s · %s", prefix8(item.Row.Session), item.Row.Name, clip(item.Detail, 60)))
		}
	} else {
		lines = append(lines, "  (none)")
	}
	lines = append(lines, "ROUTING (blocked closer naming no owner → the subject's manager)")
	if len(routing) > 0 {
		for _, item := range routing {
			lines = append(lines, fmt.Sprintf("  %s · %s (%s) · %s · %s",
				prefix8(item.row.Session), item.record.Manager, item.record.Source,
				item.row.Name, clip(item.row.Body, 50)))
		}
	} else if chainError != "" {
		lines = append(lines, fmt.Sprintf("  UNKNOWN (manager chain unreadable — %s)", clip(chainError, 90)))
	} else {
		lines = append(lines, "  (none)")
	}
	if len(unknown) > 0 {
		lines = append(lines, "UNKNOWN (could not be classified)")
		for _, item := range unknown {
			lines = append(lines, fmt.Sprintf("  %s · %s · %s", prefix8(item.Row.Session), item.Row.Name, clip(item.Detail, 60)))
		}
	}
	return strings.Join(lines, "\n")
}

// Detect runs the whole block for one round.
func Detect(ctx context.Context, document map[string]any, fixture, store string, deps Deps) string {
	rows := sessionClosers(document, deps)
	titles := routingTitles(rows)
	var managers map[string]ManagerResult
	chainError := ""
	if len(titles) > 0 {
		var err error
		managers, err = deps.ResolveMany(ctx, titles)
		if err != nil {
			chainError = err.Error()
			managers = nil
		}
	}
	noCard, routing, unknown, carded := classify(ctx, rows, managers, fixture, store, chainError, deps)
	return render(noCard, routing, unknown, carded, len(rows), chainError)
}

type parsedArgs struct {
	stdin    bool
	document string
	store    string
	fixture  string
	help     bool
	err      string
}

//nolint:gocognit // argparse-compatible parser.
func parseArgs(argv []string) parsedArgs {
	var parsed parsedArgs
	valueFlags := map[string]bool{"--document": true, "--store": true, "--fixture": true}
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if token == "-h" || token == "--help" {
			parsed.help = true
			return parsed
		}
		name := token
		value := ""
		hasValue := false
		if strings.HasPrefix(token, "--") {
			if before, after, found := strings.Cut(token, "="); found {
				name, value, hasValue = before, after, true
			}
		}
		if name == "--stdin" {
			parsed.stdin = true
			continue
		}
		if valueFlags[name] {
			if !hasValue {
				if i+1 >= len(argv) {
					parsed.err = "argument " + name + ": expected one argument"
					return parsed
				}
				i++
				value = argv[i]
			}
			switch name {
			case "--document":
				parsed.document = value
			case "--store":
				parsed.store = value
			case "--fixture":
				parsed.fixture = value
			}
			continue
		}
		parsed.err = "unrecognized arguments: " + token
		return parsed
	}
	return parsed
}

// Run executes the CLI.
func Run(argv []string, stdin io.Reader, out, errOut io.Writer) int {
	return RunWithDeps(context.Background(), argv, stdin, out, errOut, DefaultDeps())
}

// RunWithDeps executes the CLI with injected dependencies.
func RunWithDeps(ctx context.Context, argv []string, stdin io.Reader, out, errOut io.Writer, deps Deps) int {
	args := parseArgs(argv)
	if args.err != "" {
		fmt.Fprint(errOut, usageLine)
		fmt.Fprintf(errOut, "%s: error: %s\n", programName, args.err)
		return 2
	}
	if args.help {
		fmt.Fprint(out, helpText)
		return 0
	}
	var raw []byte
	var err error
	if args.document != "" {
		raw, err = os.ReadFile(args.document) //nolint:gosec // G304: --document is the operator's chosen session-map file
	} else {
		raw, err = io.ReadAll(stdin)
	}
	if err != nil {
		fmt.Fprintf(out, "DETECTORS UNKNOWN (pass not run — session map unreadable: %v)\n", err)
		return 2
	}
	var document any
	if err := json.Unmarshal(raw, &document); err != nil {
		fmt.Fprintf(out, "DETECTORS UNKNOWN (pass not run — session map unreadable: %v)\n", err)
		return 2
	}
	sessions := sessionsOf(document)
	if sessions == nil {
		fmt.Fprintln(out, "DETECTORS UNKNOWN (pass not run — session map is not an object)")
		return 2
	}
	fmt.Fprintln(out, Detect(ctx, sessions, args.fixture, args.store, deps))
	return 0
}
