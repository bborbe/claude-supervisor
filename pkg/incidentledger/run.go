// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package incidentledger

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

const usageLine = "usage: claude-wrapper incident-ledger [-h] {open,close,answer,escalate,stall,resume,share,list,prune} ..."

func usageError(errOut io.Writer, message string) int {
	fmt.Fprintln(errOut, usageLine)
	fmt.Fprintln(errOut, "claude-wrapper incident-ledger: error: "+message)
	return 2
}

func subUsageError(errOut io.Writer, command, message string) int {
	fmt.Fprintln(errOut, usageLine)
	fmt.Fprintf(errOut, "claude-wrapper incident-ledger %s: error: %s\n", command, message)
	return 2
}

func printHelp(out io.Writer) {
	fmt.Fprintln(out, usageLine)
	fmt.Fprintln(out, "The worker-blocker incident ledger (open | close | escalate | share | list | prune).")
}

type flagSpec struct {
	value    *string
	isBool   *bool
	required bool
	seen     *bool
}

func parseFlags(argv []string, out, errOut io.Writer, command string, specs map[string]*flagSpec, order []string) (int, bool) {
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if token == "-h" || token == "--help" {
			printHelp(out)
			return 0, false
		}
		name, inline, inlineSet := strings.Cut(token, "=")
		spec, ok := specs[name]
		if !ok {
			return subUsageError(errOut, command, "unrecognized arguments: "+strings.Join(argv[i:], " ")), false
		}
		value, consumed, errMessage := flagValue(argv, i, name, inline, inlineSet, spec)
		if errMessage != "" {
			return subUsageError(errOut, command, errMessage), false
		}
		i += consumed
		if spec.value != nil {
			*spec.value = value
		}
		if spec.seen != nil {
			*spec.seen = true
		}
	}
	if missing := missingRequired(specs, order); len(missing) > 0 {
		return subUsageError(errOut, command, "the following arguments are required: "+strings.Join(missing, ", ")), false
	}
	return 0, true
}

func flagValue(argv []string, index int, name, inline string, inlineSet bool, spec *flagSpec) (string, int, string) {
	if spec.isBool != nil {
		if inlineSet {
			return "", 0, "argument " + name + ": ignored explicit argument '" + inline + "'"
		}
		*spec.isBool = true
		return "", 0, ""
	}
	if inlineSet {
		return inline, 0, ""
	}
	if index+1 >= len(argv) || strings.HasPrefix(argv[index+1], "-") {
		return "", 0, "argument " + name + ": expected one argument"
	}
	return argv[index+1], 1, ""
}

func missingRequired(specs map[string]*flagSpec, order []string) []string {
	var missing []string
	for _, name := range order {
		if spec := specs[name]; spec != nil && spec.required && (spec.seen == nil || !*spec.seen) {
			missing = append(missing, name)
		}
	}
	return missing
}

func validateChoice(errOut io.Writer, command, flag, value string, choices []string) (int, bool) {
	if containsString(choices, value) {
		return 0, true
	}
	quoted := make([]string, 0, len(choices))
	for _, choice := range choices {
		quoted = append(quoted, "'"+choice+"'")
	}
	return subUsageError(errOut, command,
		"argument "+flag+": invalid choice: '"+value+"' (choose from "+strings.Join(quoted, ", ")+")"), false
}

func parseIntFlag(errOut io.Writer, command, flag, value string) (*int, int, bool) {
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return nil, subUsageError(errOut, command, "argument "+flag+": invalid int value: '"+value+"'"), false
	}
	return &parsed, 0, true
}

// Run executes the incident-ledger command.
func Run(argv []string, out, errOut io.Writer) int {
	if len(argv) == 0 {
		printHelp(out)
		return 2
	}
	if argv[0] == "-h" || argv[0] == "--help" {
		printHelp(out)
		return 0
	}
	command := argv[0]
	rest := argv[1:]
	switch command {
	case "open":
		return runOpen(rest, out, errOut)
	case "close":
		return runClose(rest, out, errOut)
	case "answer":
		return runAnswer(rest, out, errOut)
	case "escalate":
		return runEscalate(rest, out, errOut)
	case "stall":
		return runStall(rest, out, errOut)
	case "resume":
		return runResume(rest, out, errOut)
	case "share":
		return runShare(rest, out, errOut)
	case "list":
		return runList(rest, out, errOut)
	case "prune":
		return runPrune(rest, out, errOut)
	}
	return usageError(errOut, "argument command: invalid choice: '"+command+"' (choose from 'open', 'close', 'answer', 'escalate', 'stall', 'resume', 'share', 'list', 'prune')")
}

func identitySpecs(session, kind *string, sessionSeen, kindSeen *bool) (map[string]*flagSpec, []string) {
	return map[string]*flagSpec{
		"--session": {value: session, required: true, seen: sessionSeen},
		"--kind":    {value: kind, required: true, seen: kindSeen},
	}, []string{"--session", "--kind"}
}

func runOpen(argv []string, out, errOut io.Writer) int {
	var session, kind, owner, detectedBy, cardID, deadlineRaw string
	sessionSeen, kindSeen, ownerSeen, deadlineSeen := false, false, false, false
	specs, order := identitySpecs(&session, &kind, &sessionSeen, &kindSeen)
	specs["--owner"] = &flagSpec{value: &owner, required: true, seen: &ownerSeen}
	specs["--detected-by"] = &flagSpec{value: &detectedBy}
	specs["--card-id"] = &flagSpec{value: &cardID}
	specs["--deadline-seconds"] = &flagSpec{value: &deadlineRaw, seen: &deadlineSeen}
	order = append(order, "--owner")
	if code, ok := parseFlags(argv, out, errOut, "open", specs, order); !ok {
		return code
	}
	if code, ok := validateChoice(errOut, "open", "--kind", kind, KINDS); !ok {
		return code
	}
	var deadline *int
	if deadlineSeen {
		parsed, code, ok := parseIntFlag(errOut, "open", "--deadline-seconds", deadlineRaw)
		if !ok {
			return code
		}
		deadline = parsed
	}
	return CmdOpen(OpenArgs{
		Session: session, Kind: kind, Owner: owner, DetectedBy: detectedBy,
		CardID: cardID, DeadlineSeconds: deadline,
	}, out, errOut)
}

func runClose(argv []string, out, errOut io.Writer) int {
	var session, kind, outcome, evidence string
	sessionSeen, kindSeen, evidenceSeen, outcomeSeen := false, false, false, false
	specs, order := identitySpecs(&session, &kind, &sessionSeen, &kindSeen)
	specs["--outcome"] = &flagSpec{value: &outcome, seen: &outcomeSeen}
	specs["--resume-evidence"] = &flagSpec{value: &evidence, required: true, seen: &evidenceSeen}
	order = append(order, "--resume-evidence")
	if code, ok := parseFlags(argv, out, errOut, "close", specs, order); !ok {
		return code
	}
	if outcomeSeen {
		if code, ok := validateChoice(errOut, "close", "--outcome", outcome, ALL_OUTCOMES); !ok {
			return code
		}
	}
	return CmdClose(CloseArgs{Session: session, Kind: kind, Outcome: outcome, ResumeEvidence: evidence}, out, errOut)
}

func runAnswer(argv []string, out, errOut io.Writer) int {
	var session, kind, by, bySession string
	sessionSeen, kindSeen, bySeen := false, false, false
	specs, order := identitySpecs(&session, &kind, &sessionSeen, &kindSeen)
	specs["--by"] = &flagSpec{value: &by, required: true, seen: &bySeen}
	specs["--by-session"] = &flagSpec{value: &bySession}
	order = append(order, "--by")
	if code, ok := parseFlags(argv, out, errOut, "answer", specs, order); !ok {
		return code
	}
	if code, ok := validateChoice(errOut, "answer", "--by", by, []string{"manager", "operator"}); !ok {
		return code
	}
	return CmdAnswer(AnswerArgs{Session: session, Kind: kind, By: by, BySession: bySession}, out, errOut)
}

func runEscalate(argv []string, out, errOut io.Writer) int {
	var roundID string
	var dryRun bool
	specs := map[string]*flagSpec{
		"--round-id": {value: &roundID},
		"--dry-run":  {isBool: &dryRun},
	}
	if code, ok := parseFlags(argv, out, errOut, "escalate", specs, nil); !ok {
		return code
	}
	return CmdEscalate(EscalateArgs{RoundID: roundID, DryRun: dryRun}, out, errOut)
}

func runStall(argv []string, out, errOut io.Writer) int {
	var driveLedger, roundID string
	var dryRun bool
	specs := map[string]*flagSpec{
		"--drive-ledger": {value: &driveLedger},
		"--round-id":     {value: &roundID},
		"--dry-run":      {isBool: &dryRun},
	}
	if code, ok := parseFlags(argv, out, errOut, "stall", specs, nil); !ok {
		return code
	}
	return CmdStall(StallArgs{DriveLedger: driveLedger, RoundID: roundID, DryRun: dryRun}, out, errOut)
}

func runResume(argv []string, out, errOut io.Writer) int {
	var projectsRoot string
	var dryRun bool
	specs := map[string]*flagSpec{
		"--projects-root": {value: &projectsRoot},
		"--dry-run":       {isBool: &dryRun},
	}
	if code, ok := parseFlags(argv, out, errOut, "resume", specs, nil); !ok {
		return code
	}
	return CmdResume(ResumeArgs{ProjectsRoot: projectsRoot, DryRun: dryRun}, out, errOut)
}

func runShare(argv []string, out, errOut io.Writer) int {
	var daysRaw string
	daysSeen := false
	specs := map[string]*flagSpec{"--days": {value: &daysRaw, seen: &daysSeen}}
	if code, ok := parseFlags(argv, out, errOut, "share", specs, nil); !ok {
		return code
	}
	var days *int
	if daysSeen {
		parsed, code, ok := parseIntFlag(errOut, "share", "--days", daysRaw)
		if !ok {
			return code
		}
		days = parsed
	}
	return CmdShare(ShareArgs{Days: days}, out, errOut)
}

func runList(argv []string, out, errOut io.Writer) int {
	var daysRaw string
	daysSeen := false
	var open bool
	specs := map[string]*flagSpec{
		"--days": {value: &daysRaw, seen: &daysSeen},
		"--open": {isBool: &open},
	}
	if code, ok := parseFlags(argv, out, errOut, "list", specs, nil); !ok {
		return code
	}
	var days *int
	if daysSeen {
		parsed, code, ok := parseIntFlag(errOut, "list", "--days", daysRaw)
		if !ok {
			return code
		}
		days = parsed
	}
	return CmdList(ListArgs{Days: days, Open: open}, out, errOut)
}

func runPrune(argv []string, out, errOut io.Writer) int {
	var maxAgeRaw string
	maxAgeSeen := false
	specs := map[string]*flagSpec{"--max-age-hours": {value: &maxAgeRaw, seen: &maxAgeSeen}}
	if code, ok := parseFlags(argv, out, errOut, "prune", specs, nil); !ok {
		return code
	}
	maxAge := 24 * 30.0
	if maxAgeSeen {
		parsed, err := strconv.ParseFloat(maxAgeRaw, 64)
		if err != nil {
			return subUsageError(errOut, "prune", "argument --max-age-hours: invalid float value: '"+maxAgeRaw+"'")
		}
		maxAge = parsed
	}
	return CmdPrune(PruneArgs{MaxAgeHours: maxAge}, out, errOut)
}
