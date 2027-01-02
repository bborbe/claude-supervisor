// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"regexp"
	"strings"
)

var (
	// kubectlValueFlags consume the next token as a value.
	kubectlValueFlags = map[string]bool{
		"-n": true, "--namespace": true, "-o": true, "--output": true,
		"-l": true, "--selector": true, "-c": true, "--container": true,
	}
	// kubectlOutputFlag matches `-oyaml` / `-ojson`, including a longer suffix.
	kubectlOutputFlag = regexp.MustCompile(`^-o(yaml|json)`)
)

// kubectlMutations are the verbs that change the cluster.
var kubectlMutations = map[string]bool{
	"delete": true, "drain": true, "cordon": true, "taint": true, "replace": true,
	"edit": true, "patch": true, "create": true, "exec": true, "port-forward": true,
	"cp": true, "attach": true, "debug": true,
}

// KubectlForm returns the form a kubectl-shaped command takes, or "".
//
// A bare `kubectl` or an unknown wrapper is `cluster-unknown-env`: the environment cannot be
// resolved, so the call cannot be proven non-prod.
func KubectlForm(argv []string) (string, error) {
	if len(argv) == 0 {
		return "", nil
	}
	name := path.Base(argv[0])
	if !strings.HasPrefix(name, "kubectl") {
		return "", nil
	}
	if prodWrappers[name] {
		if name == nukeProdWrapper && nukeProdReadOnlyKubectl(argv) {
			// A read-only check on nuke prod: the operator's limit of 2027-01-02 lets a manager
			// answer it.
			return "", nil
		}
		return "prod", nil
	}
	if !devWrappers[name] {
		return "cluster-unknown-env", nil
	}
	args := argv[1:]

	values := make(map[int]bool, len(args))
	for i, arg := range args {
		if kubectlValueFlags[arg] {
			values[i+1] = true
		}
	}
	for i := range values {
		if i < len(args) && args[i] == "prod" && i > 0 &&
			(args[i-1] == "-n" || args[i-1] == "--namespace") {
			return "prod", nil
		}
	}
	for _, arg := range args {
		if arg == "--namespace=prod" || arg == "-n=prod" {
			return "prod", nil
		}
	}

	positional := make([]string, 0, len(args))
	for i, arg := range args {
		if values[i] || strings.HasPrefix(arg, "-") {
			continue
		}
		positional = append(positional, arg)
	}

	if (len(positional) > 0 && strings.Contains(positional[0], "$")) || valueHasExpansion(args, values) {
		return "", unverifiable("kubectl: an expansion decides the verb or namespace")
	}

	verb := ""
	if len(positional) > 0 {
		verb = positional[0]
	}
	if kubectlMutations[verb] {
		return "cluster-mutation", nil
	}
	if verb == "apply" {
		for _, arg := range args {
			if strings.HasPrefix(arg, "--dry-run") {
				return "", nil
			}
		}
		return "cluster-mutation", nil
	}
	if verb == "get" {
		for _, operand := range positional[1:] {
			if operand == "secret" || operand == "secrets" || strings.HasPrefix(operand, "secret/") {
				return "secret", nil
			}
		}
		outputs := make([]string, 0, len(values))
		for i := range values {
			if i < len(args) && (args[i-1] == "-o" || args[i-1] == "--output") {
				outputs = append(outputs, args[i])
			}
		}
		for _, arg := range args {
			if strings.HasPrefix(arg, "-o=") || strings.HasPrefix(arg, "--output=") ||
				kubectlOutputFlag.MatchString(arg) {
				if strings.Contains(arg, "=") {
					outputs = append(outputs, strings.SplitN(arg, "=", 2)[1])
				} else {
					outputs = append(outputs, arg[2:])
				}
			}
		}
		for _, output := range outputs {
			output = strings.TrimLeft(output, "=")
			if output == "yaml" || output == "json" {
				// last-applied-configuration embeds the object, credentials included.
				return "secret", nil
			}
		}
	}
	return "", nil
}

// valueHasExpansion reports whether any option VALUE carries a shell expansion.
func valueHasExpansion(args []string, values map[int]bool) bool {
	for i := range values {
		if i < len(args) && strings.HasPrefix(args[i], "$") {
			return true
		}
	}
	return false
}
