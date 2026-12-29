// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package topicstart

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// fleetCeiling resolves the fleet-wide manager ceiling from the supervisor
// config, the same key the open endpoint enforces. Zero means it could not be
// resolved; the per-topic bound still holds and the open endpoint still
// enforces its own ceiling.
func fleetCeiling(ctx context.Context) int {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0
	}
	path, err := pkg.SupervisorConfigPath(ctx, home, os.Getenv)
	if err != nil {
		return 0
	}
	file := pkg.LoadSpawnConfig(ctx, path)
	limits, err := pkg.ResolveMaxManagers(ctx, file, path)
	if err != nil || limits.Limit == nil {
		return 0
	}
	return *limits.Limit
}

// Run is the `topic-start decide` CLI: the request on stdin, the decision on
// stdout. Exit 2 on bad usage or a malformed request, with nothing on stdout.
func Run(
	ctx context.Context,
	args []string,
	reader VaultReader,
	now func() time.Time,
	stdin io.Reader,
	out, errOut io.Writer,
) int {
	if len(args) == 0 || args[0] != "decide" {
		_, _ = fmt.Fprintln(errOut, "topic-start: usage: topic-start decide "+
			"--vault NAME --topic NAME < request.json")
		return 2
	}
	flags := flag.NewFlagSet("topic-start decide", flag.ContinueOnError)
	flags.SetOutput(errOut)
	vault := flags.String("vault", "", "vault name, as vault-api knows it")
	topic := flags.String("topic", "", "the topic manager's own topic")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if *vault == "" || *topic == "" {
		_, _ = fmt.Fprintln(errOut, "topic-start: --vault and --topic are required")
		return 2
	}
	var request Request
	decoder := json.NewDecoder(stdin)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		_, _ = fmt.Fprintf(errOut, "topic-start: malformed request: %v\n", err)
		return 2
	}
	if _, err := decoder.Token(); err != io.EOF {
		_, _ = fmt.Fprintln(errOut, "topic-start: malformed request: text after the JSON object")
		return 2
	}
	request.Topic = *topic
	if err := ValidateRequest(ctx, request); err != nil {
		_, _ = fmt.Fprintf(errOut, "topic-start: %v\n", err)
		return 2
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(errOut, "topic-start: cancelled: %v\n", err)
		return 2
	}
	decision := Decider{
		Pages:     &VaultPages{Reader: reader, Vault: *vault},
		FleetSoft: fleetCeiling(ctx),
		Now:       now,
	}.Decide(ctx, request)
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", " ")
	if err := encoder.Encode(decision); err != nil {
		_, _ = fmt.Fprintf(errOut, "topic-start: write decision: %v\n", err)
		return 2
	}
	return 0
}
