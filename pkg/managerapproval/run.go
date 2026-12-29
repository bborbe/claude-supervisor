// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerapproval

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// gitTimeout bounds one git read of the vault.
const gitTimeout = 20 * time.Second

// GitHistory reads page revisions from the vault's git repository.
type GitHistory struct {
	Root string
}

// TextsAround returns the page at the last commit before `at` and at the first commit at
// or after it. The sync daemon commits a write shortly after it happens, so the page as it
// was approved lies between the two. Renames are followed: without that, a page moved
// after its approval would read as first written on the day of the move. A missing side is
// an error, which the caller treats as "no baseline".
func (g GitHistory) TextsAround(
	ctx context.Context, path string, at time.Time,
) (before, after string, err error) {
	log, err := g.git(ctx, "log", "--follow", "--format=%x01%H %ct", "--name-only", "--", path)
	if err != nil {
		return "", "", errors.Wrapf(ctx, err, "read history of %s", path)
	}
	older, newer := "", ""
	for _, entry := range strings.Split(log, "\x01") {
		lines := strings.Split(strings.TrimSpace(entry), "\n")
		var hash string
		var seconds int64
		if _, err := fmt.Sscanf(lines[0], "%s %d", &hash, &seconds); err != nil {
			continue
		}
		name := path
		if last := strings.TrimSpace(lines[len(lines)-1]); len(lines) > 1 && last != "" {
			name = last
		}
		if seconds < at.Unix() {
			older = hash + ":" + name
			break
		}
		newer = hash + ":" + name
	}
	if older == "" || newer == "" {
		return "", "", errors.Errorf(ctx, "no revisions of %s around %s", path, at.Format(time.RFC3339))
	}
	if before, err = g.git(ctx, "show", older); err != nil {
		return "", "", errors.Wrapf(ctx, err, "read %s", older)
	}
	if after, err = g.git(ctx, "show", newer); err != nil {
		return "", "", errors.Wrapf(ctx, err, "read %s", newer)
	}
	return before, after, nil
}

func (g GitHistory) git(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	full := append([]string{"-C", g.Root, "--literal-pathspecs", "-c", "core.quotepath=false"}, args...)
	out, err := exec.CommandContext(ctx, "git", full...).Output() // #nosec G204 -- fixed binary, no shell
	if err != nil {
		return "", errors.Wrapf(ctx, err, "git %s", args[0])
	}
	return string(out), nil
}

// Run is the `manager-approval decide` CLI: the request on stdin, the decision on stdout.
// Exit 2 on bad usage or a malformed request, with nothing on stdout.
func Run(
	ctx context.Context,
	args []string,
	reader VaultReader,
	answers Answers,
	cards Cards,
	stdin io.Reader,
	out, errOut io.Writer,
) int {
	if len(args) == 0 || args[0] != "decide" {
		_, _ = fmt.Fprintln(errOut, "manager-approval: usage: manager-approval decide "+
			"--vault NAME --vault-root DIR --tier goal|topic --subject NAME < request.json")
		return 2
	}
	flags := flag.NewFlagSet("manager-approval decide", flag.ContinueOnError)
	flags.SetOutput(errOut)
	vault := flags.String("vault", "", "vault name, as vault-api knows it")
	root := flags.String("vault-root", "", "vault root directory, for the page history")
	tier := flags.String("tier", "", "tier of the asking manager: goal or topic")
	subject := flags.String("subject", "", "the manager's own goal or topic")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if *vault == "" || *root == "" || *subject == "" || (*tier != string(TierGoal) && *tier != string(TierTopic)) {
		_, _ = fmt.Fprintln(errOut, "manager-approval: --vault, --vault-root, --tier goal|topic and --subject are required")
		return 2
	}
	var request Request
	decoder := json.NewDecoder(stdin)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		_, _ = fmt.Fprintf(errOut, "manager-approval: malformed request: %v\n", err)
		return 2
	}
	if _, err := decoder.Token(); err != io.EOF {
		_, _ = fmt.Fprintln(errOut, "manager-approval: malformed request: text after the JSON object")
		return 2
	}
	if request.Capacity.Live == nil || request.Capacity.Soft == nil {
		_, _ = fmt.Fprintln(errOut, "manager-approval: malformed request: cap needs live and soft")
		return 2
	}
	request.Tier, request.Subject = Tier(*tier), *subject
	decision := Decider{
		Pages:   &VaultPages{Reader: reader, Vault: *vault},
		History: GitHistory{Root: *root},
		Answers: answers,
		Cards:   cards,
	}.Decide(ctx, request)
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", " ")
	if err := encoder.Encode(decision); err != nil {
		_, _ = fmt.Fprintf(errOut, "manager-approval: write decision: %v\n", err)
		return 2
	}
	return 0
}
