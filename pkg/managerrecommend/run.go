// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerrecommend

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

// Run is the `manager-recommend decide` CLI: the decision on stdout.
// Exit 2 on bad usage, an unreadable vault or a malformed date, with nothing on stdout.
func Run(ctx context.Context, args []string, reader VaultReader, out, errOut io.Writer) int {
	if len(args) == 0 || args[0] != "decide" {
		_, _ = fmt.Fprintln(errOut, "manager-recommend: usage: manager-recommend decide "+
			"--vault NAME --tier goal|topic --subject NAME --today YYYY-MM-DD")
		return 2
	}
	flags := flag.NewFlagSet("manager-recommend decide", flag.ContinueOnError)
	flags.SetOutput(errOut)
	vault := flags.String("vault", "", "vault name, as vault-api knows it")
	tier := flags.String("tier", "", "tier of the asking manager: goal or topic")
	subject := flags.String("subject", "", "the manager's own goal or topic")
	today := flags.String("today", "", "today's local date as YYYY-MM-DD")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if *vault == "" || *subject == "" || (*tier != string(TierGoal) && *tier != string(TierTopic)) {
		_, _ = fmt.Fprintln(errOut, "manager-recommend: --vault, --tier goal|topic and --subject are required")
		return 2
	}
	day, ok := ParseDay(*today)
	if !ok {
		_, _ = fmt.Fprintln(errOut, "manager-recommend: --today must be YYYY-MM-DD")
		return 2
	}
	decision, err := Decider{Pages: &VaultPages{Reader: reader, Vault: *vault}}.
		Decide(ctx, Tier(*tier), *subject, day.Format("2006-01-02"))
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "manager-recommend: %v\n", err)
		return 2
	}
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", " ")
	if err := encoder.Encode(decision); err != nil {
		_, _ = fmt.Fprintf(errOut, "manager-recommend: write decision: %v\n", err)
		return 2
	}
	return 0
}
