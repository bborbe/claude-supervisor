// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

const (
	operatorFlagName = "deny-stale-operator-flag-write"

	operatorFlagReadTimeout = 5 * time.Second

	operatorFlagTranscriptTimeout = 30 * time.Second

	operatorFlagHandOver = "If the operator should decide this now, post an approval card; the command " +
		"runs once they approve it:\n" +
		"  attention-controller-approve-run --cmd '<the same command>' --reason '<why>' --cwd <dir>\n" +
		"Otherwise leave the flag as it is and continue."

	operatorFlagProvenance = "Blocked: a page's flag provenance (flag_set_by, flag_set_at) is written " +
		"only together with the flag itself (`--by <actor>`); a direct write to it is refused.\n\n" +
		operatorFlagHandOver

	operatorFlagLiteral = "Blocked: this command may write a page's flag, but the page or the field is " +
		"not written out, so the check that protects the operator's flag cannot read it. Write the " +
		"vault-cli call with the literal page name, field and value, without a wrapper function " +
		"or a computed variable."
)

// FlagProvenance is who set a page's flag and when. SetBy is empty on a page
// without a flag.
type FlagProvenance struct {
	SetBy string
	SetAt time.Time
}

// FlagProvenanceReader reads the provenance of the page a vault-cli call names,
// resolving the vault the way the guarded command would run: from the tool call's
// own cwd, not the hook process's.
type FlagProvenanceReader func(ctx context.Context, write FlagWrite, cwd string) (FlagProvenance, error)

// OperatorFlagGuard keeps a session from undoing the operator's flag on an old
// answer, and from writing a flag in the operator's name without any word from
// them.
//
// On 2026-12-27 a headless worker removed a flag 14 seconds after the operator
// had set it, because it still followed an answer from the day before. The page
// alone cannot tell the two apart, and a time or an answer the caller supplies
// proves nothing. The transcript can: Claude Code marks what a person typed.
type OperatorFlagGuard struct {
	readProvenance FlagProvenanceReader
}

// NewOperatorFlagGuard returns the guard reading pages through vault-cli.
func NewOperatorFlagGuard() *OperatorFlagGuard {
	return NewOperatorFlagGuardWithReader(readFlagProvenance)
}

// NewOperatorFlagGuardWithReader returns the guard with its page reader injected.
func NewOperatorFlagGuardWithReader(reader FlagProvenanceReader) *OperatorFlagGuard {
	return &OperatorFlagGuard{readProvenance: reader}
}

// Name returns the guard's name. It replaces no script: the rule is new.
func (g *OperatorFlagGuard) Name() string { return operatorFlagName }

// Applies reports whether this is a Bash call.
func (g *OperatorFlagGuard) Applies(input Input) bool { return input.IsBash() }

// Evaluate refuses a flag write the operator's own words do not cover.
func (g *OperatorFlagGuard) Evaluate(input Input) Decision {
	command, _ := input.BashCommand()
	// Every command is parsed: a substring test on the raw text misses a program
	// or field split by quotes (`"vault"-cli`, `"fl""ag"`).
	writes := FlagWrites(command)
	if len(writes) == 0 {
		return Decision{}
	}
	// A direct provenance write or a write the command does not spell out is
	// refused before reading anything: no word from the operator can allow it.
	for _, write := range writes {
		if write.DirectProvenance {
			return DenyDecision(operatorFlagProvenance)
		}
		if write.Unresolved {
			return DenyDecision(operatorFlagLiteral)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), operatorFlagTranscriptTimeout)
	defer cancel()
	// A transcript that cannot be read in full (missing, unreadable, timed out)
	// proves no word from the operator: the zero value denies.
	spoke, err := ReadOperatorInput(ctx, input.TranscriptPath)
	if err != nil {
		spoke = OperatorInput{}
	}
	for _, write := range writes {
		if decision := g.evaluateWrite(ctx, write, spoke, input.Cwd); decision.Deny {
			return decision
		}
	}
	return Decision{}
}

func (g *OperatorFlagGuard) evaluateWrite(
	ctx context.Context, write FlagWrite, spoke OperatorInput, cwd string,
) Decision {
	if write.AsOperator {
		if !spoke.Present {
			return DenyDecision(fmt.Sprintf(
				"Blocked: this would set the flag on %s %q as the operator (--by %s), but the "+
					"operator has written nothing in this session, or nothing since it last ran "+
					"headless.\n\n%s",
				write.Kind, write.Page, write.By, operatorFlagHandOver,
			))
		}
		return Decision{}
	}
	provenance, err := g.readProvenance(ctx, write, cwd)
	if err != nil {
		return DenyDecision(fmt.Sprintf(
			"Blocked: could not read who set the flag on %s %q, so a flag of the operator cannot "+
				"be ruled out: %s\n\n%s", write.Kind, write.Page, firstLine(err.Error()),
			operatorFlagHandOver,
		))
	}
	if !isOperatorActor(provenance.SetBy) {
		return Decision{}
	}
	if provenance.SetAt.IsZero() {
		return DenyDecision(fmt.Sprintf(
			"Blocked: the operator set the flag on %s %q, but the time it was set is missing or "+
				"unreadable, so a newer word from the operator cannot be shown against it.\n\n%s",
			write.Kind, write.Page, operatorFlagHandOver,
		))
	}
	if spoke.Present && !spoke.Last.IsZero() && spoke.Last.After(provenance.SetAt) {
		return Decision{}
	}
	return DenyDecision(fmt.Sprintf(
		"Blocked: the operator set the flag on %s %q at %s, and has written nothing in this "+
			"session since, or nothing since it last ran headless. An older answer to clear the "+
			"flag does not cover this newer flag. The fleet never sets a flag as the operator: "+
			"this one is their own.\n\n%s",
		write.Kind, write.Page, provenance.SetAt.Local().Format("2006-01-02 15:04:05 MST"),
		operatorFlagHandOver,
	))
}

// isOperatorActor reports whether a flag_set_by value stands for the operator.
func isOperatorActor(actor string) bool {
	switch strings.ToLower(strings.TrimSpace(actor)) {
	case "operator", "legacy":
		return true
	}
	return false
}

// readFlagProvenance asks vault-cli, so the page is resolved exactly as the
// guarded command would resolve it: from the cwd the tool call runs in, since a
// call without --vault takes its vault from there. It runs the installed
// vault-cli, never the path the command names: the command is not approved yet,
// and running a program it chose would execute that program unapproved.
func readFlagProvenance(ctx context.Context, write FlagWrite, cwd string) (FlagProvenance, error) {
	ctx, cancel := context.WithTimeout(ctx, operatorFlagReadTimeout)
	defer cancel()
	get := func(key string) (string, error) {
		args := append(append([]string{}, write.Globals...), write.Kind, "get", "--", write.Page, key)
		var stderr bytes.Buffer
		command := exec.CommandContext(ctx, vaultCLI, args...) //#nosec G204 -- fixed binary, arguments are parsed from the command
		command.Dir = cwd
		command.Stderr = &stderr
		out, err := command.Output()
		if err != nil {
			return "", errors.Wrapf(ctx, err, "%s", firstLine(strings.TrimSpace(stderr.String())))
		}
		return strings.TrimSpace(string(out)), nil
	}
	setBy, err := get("flag_set_by")
	if err != nil || setBy == "" {
		return FlagProvenance{}, err
	}
	setAt, err := get("flag_set_at")
	if err != nil {
		return FlagProvenance{}, err
	}
	return FlagProvenance{SetBy: setBy, SetAt: parseFlagTime(setAt)}, nil
}

// parseFlagTime reads the forms vault-cli prints: Go's own time text for a YAML
// timestamp, RFC 3339 for a quoted one. Anything else is the zero time.
func parseFlagTime(value string) time.Time {
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999 -0700 MST",
		"2006-01-02 15:04:05.999999999 -0700 -0700",
		time.RFC3339Nano,
	} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed
		}
	}
	return time.Time{}
}
