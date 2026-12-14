// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention

import (
	"fmt"
	"strconv"
	"strings"
)

// DefaultGateTimeout is the gate arm's default wait, in seconds.
const DefaultGateTimeout = 900.0

// DefaultGateInterval is the gate arm's default poll interval, in seconds.
const DefaultGateInterval = 2.0

// MainDeps is the entry point's environment.
type MainDeps struct {
	AskDeps
	Clock func() float64
	Sleep func(seconds float64)
}

// Main dispatches `ask`, `gate` and `poll`.
//
// Exit codes match the Python's: 2 for a usage error or refusal, 1 for a store failure,
// 0 otherwise.
func Main(argv []string, deps MainDeps) int {
	if len(argv) == 0 {
		_, _ = fmt.Fprintln(deps.Out, "usage: pod-attention {ask,gate,poll} ...")
		return 2
	}
	switch argv[0] {
	case "ask":
		args, err := parseAsk(argv[1:])
		if err != nil {
			_, _ = fmt.Fprintf(deps.Out, "%s\n", err.Error())
			return 2
		}
		return CmdAsk(args, deps.AskDeps)
	case "gate":
		args, err := parseGate(argv[1:])
		if err != nil {
			_, _ = fmt.Fprintf(deps.Out, "%s\n", err.Error())
			return 2
		}
		return CmdGate(args, GateDeps{
			StoreDeps: deps.StoreDeps, Environ: deps.Environ, Now: deps.Now,
			Clock: deps.Clock, Sleep: deps.Sleep, Out: deps.Out,
		})
	case "poll":
		if len(argv) != 2 {
			_, _ = fmt.Fprintln(deps.Out, "usage: pod-attention poll <item_id>")
			return 2
		}
		if Guard(deps.StoreDeps, deps.Out) {
			return 2
		}
		item, err := FetchItem(deps.StoreDeps, argv[1])
		if err != nil {
			return reportStoreFailure(err, deps)
		}
		return RenderPoll(item, deps.Out)
	}
	_, _ = fmt.Fprintf(deps.Out, "invalid choice: %s\n", pyRepr(argv[0]))
	return 2
}

// reportStoreFailure prints the failure the Python prints for this arm and returns 1.
func reportStoreFailure(err error, deps MainDeps) int {
	if storeErr, ok := err.(*StoreError); ok {
		_, _ = fmt.Fprintf(deps.Out, "FAILED: store returned %d\n", storeErr.Code)
		return 1
	}
	_, _ = fmt.Fprintf(deps.Out, "FAILED: attention store unreachable at %s (%s)\n",
		deps.StoreDeps.Store, err.Error())
	return 1
}

// parseAsk parses the `ask` subcommand's flags.
func parseAsk(argv []string) (AskArgs, error) {
	args := AskArgs{InterruptClass: "pick"}
	seen := map[string]bool{}
	for i := 0; i < len(argv); i++ {
		name, value, next, ok := splitFlag(argv, i)
		if !ok {
			return args, fmt.Errorf("unrecognized arguments: %s", argv[i])
		}
		i = next
		if name == "--option" {
			args.Option = append(args.Option, value)
			continue
		}
		if err := assignAsk(&args, name, value); err != nil {
			return args, err
		}
		seen[name] = true
	}
	for _, required := range []string{"--dedup-key", "--payload"} {
		if !seen[required] {
			return args, fmt.Errorf("the following arguments are required: %s", required)
		}
	}
	return args, nil
}

// parseGate parses the `gate` subcommand's flags.
func parseGate(argv []string) (GateArgs, error) {
	args := GateArgs{Timeout: DefaultGateTimeout, Interval: DefaultGateInterval}
	seen := map[string]bool{}
	for i := 0; i < len(argv); i++ {
		name, value, next, ok := splitFlag(argv, i)
		if !ok {
			return args, fmt.Errorf("unrecognized arguments: %s", argv[i])
		}
		i = next
		switch name {
		case "--producer-id":
			args.ProducerID = value
		case "--liveness-ref":
			args.LivenessRef = value
		case "--expires-at":
			args.ExpiresAt = value
		case "--dedup-key":
			args.DedupKey = value
		case "--payload":
			args.Payload = value
		case "--timeout", "--interval":
			seconds, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return args, fmt.Errorf("argument %s: invalid float value: %s", name, pyRepr(value))
			}
			if name == "--timeout" {
				args.Timeout = seconds
			} else {
				args.Interval = seconds
			}
		default:
			return args, fmt.Errorf("unrecognized arguments: %s", name)
		}
		seen[name] = true
	}
	for _, required := range []string{"--dedup-key", "--payload"} {
		if !seen[required] {
			return args, fmt.Errorf("the following arguments are required: %s", required)
		}
	}
	return args, nil
}

// assignAsk applies one `ask` flag.
func assignAsk(args *AskArgs, name, value string) error {
	switch name {
	case "--dedup-key":
		args.DedupKey = value
	case "--payload":
		args.Payload = value
	case "--recommend":
		args.Recommend = value
	case "--producer-id":
		args.ProducerID = value
	case "--interrupt-class":
		args.InterruptClass = value
	case "--liveness-ref":
		args.LivenessRef = value
	case "--expires-at":
		args.ExpiresAt = value
	default:
		return fmt.Errorf("unrecognized arguments: %s", name)
	}
	return nil
}

// splitFlag reads `--name value` or `--name=value` at argv[i] and returns the index of
// the token that carried the value.
func splitFlag(argv []string, i int) (name, value string, next int, ok bool) {
	token := argv[i]
	if !strings.HasPrefix(token, "--") {
		return "", "", i, false
	}
	if at := strings.Index(token, "="); at >= 0 {
		return token[:at], token[at+1:], i, true
	}
	if i+1 >= len(argv) {
		return token, "", i, true
	}
	return token, argv[i+1], i + 1, true
}
