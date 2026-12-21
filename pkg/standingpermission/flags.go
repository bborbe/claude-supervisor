// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package standingpermission

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

// flagSpec declares one flag a verb accepts.
type flagSpec struct {
	name     string
	required bool
	isInt    bool
}

// parsedFlags is one verb's parsed arguments.
type parsedFlags struct {
	values map[string]string
	ints   map[string]int
	seen   map[string]bool
}

// parseFlags parses `--name value` / `--name=value` the way the Python argparse did:
// every flag is long-form, order-free, and a missing required flag is a usage error
// (exit 2) whose message names it.
func parseFlags(verb string, argv []string, specs []flagSpec, errOut io.Writer) (*parsedFlags, bool) {
	byName := make(map[string]flagSpec, len(specs))
	for _, spec := range specs {
		byName["--"+spec.name] = spec
	}
	parsed := &parsedFlags{
		values: map[string]string{},
		ints:   map[string]int{},
		seen:   map[string]bool{},
	}
	for i := 0; i < len(argv); i++ {
		name, value, hasValue, ok := splitFlagArg(argv[i])
		if !ok {
			fmt.Fprintf(errOut, "standing-permission %s: unrecognized arguments: %s\n", verb, argv[i])
			return nil, false
		}
		spec, known := byName[name]
		if !known {
			fmt.Fprintf(errOut, "standing-permission %s: unrecognized arguments: %s\n", verb, argv[i])
			return nil, false
		}
		if !hasValue {
			if i+1 >= len(argv) {
				fmt.Fprintf(errOut, "standing-permission %s: argument %s: expected one argument\n", verb, name)
				return nil, false
			}
			i++
			value = argv[i]
		}
		if !parsed.set(verb, spec, value, errOut) {
			return nil, false
		}
	}
	if missing := parsed.missing(specs); len(missing) > 0 {
		fmt.Fprintf(errOut,
			"standing-permission %s: error: the following arguments are required: %s\n",
			verb, strings.Join(missing, ", "))
		return nil, false
	}
	return parsed, true
}

// splitFlagArg splits one argv token into flag name and optional inline value.
func splitFlagArg(arg string) (string, string, bool, bool) {
	if !strings.HasPrefix(arg, "--") {
		return "", "", false, false
	}
	if eq := strings.IndexByte(arg, '='); eq >= 0 {
		return arg[:eq], arg[eq+1:], true, true
	}
	return arg, "", false, true
}

// set records one parsed flag value.
func (p *parsedFlags) set(verb string, spec flagSpec, value string, errOut io.Writer) bool {
	p.seen[spec.name] = true
	if !spec.isInt {
		p.values[spec.name] = value
		return true
	}
	number, err := strconv.Atoi(value)
	if err != nil {
		fmt.Fprintf(errOut, "standing-permission %s: argument --%s: invalid int value: %s\n",
			verb, spec.name, pyRepr(value))
		return false
	}
	p.ints[spec.name] = number
	return true
}

// missing lists the required flags that were never named.
func (p *parsedFlags) missing(specs []flagSpec) []string {
	missing := make([]string, 0)
	for _, spec := range specs {
		if spec.required && !p.seen[spec.name] {
			missing = append(missing, "--"+spec.name)
		}
	}
	return missing
}

// str returns a string flag's value.
func (p *parsedFlags) str(name string) string { return p.values[name] }

// int returns an int flag's value.
func (p *parsedFlags) int(name string) int { return p.ints[name] }
