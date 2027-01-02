// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"regexp"
	"strings"
)

// The operator's limit of 2027-01-02: a manager may answer a command that only reads on nuke
// prod; changes, deploys and anything that can show secrets stay with the operator.
//
// It loosens exactly two prod shapes and nothing else:
//
//   - a `kubectlnukeprod` invocation whose verb is on the read-only allow list, with no secret
//     read, no full dump and `--raw` only for a GET of the Prometheus query or rules API;
//   - a read-only `git` invocation whose own arguments name a `*-prod` checkout.
//
// Every other prod form — `BRANCH=prod`, `kubectlprod`, `kubectlsmallprod`, a `*-prod` path on
// any other command, a mutating verb, a secret read, an expansion the check cannot resolve —
// stays operator tier.

var (
	// nukeProdWrapper is the one prod-cluster wrapper the read-only rule covers.
	nukeProdWrapper = "kubectlnukeprod"

	// kubectlReadOnlyVerbs are the kubectl verbs that only read on nuke prod.
	kubectlReadOnlyVerbs = map[string]bool{
		"get": true, "describe": true, "logs": true, "top": true,
		"api-resources": true, "version": true,
	}

	// kubectlReadOnlyOutputs are the only `-o` / `--output` values the read-only rule allows.
	// Every other output can dump a whole object (yaml, json, jsonpath, go-template, custom
	// columns), so it stays operator tier.
	kubectlReadOnlyOutputs = map[string]bool{"wide": true, "name": true}

	// prometheusRawPath matches the `get --raw` path the read-only rule allows: a GET through
	// the API server's service or pod proxy to the Prometheus query or rules API. The query
	// string is split off before the match, so an expansion there (`?query=$Q`) is allowed.
	prometheusRawPath = regexp.MustCompile(
		`^/api/v1/namespaces/[a-z0-9][a-z0-9-]*/(services|pods)/[a-z0-9][a-z0-9.-]*(:[0-9]+)?/proxy/api/v1/(query|query_range|series|labels|label/[A-Za-z_][A-Za-z0-9_]*/values|rules|alerts)$`)

	// gitReadOnlySubcommands are the git subcommands the prod-checkout rule allows.
	gitReadOnlySubcommands = map[string]bool{
		"status": true, "log": true, "diff": true, "show": true, "branch": true,
		"rev-parse": true, "describe": true, "ls-files": true, "blame": true,
	}

	// gitReadOnlyForcingFlags put `git branch` in listing mode, so an operand is a pattern or a
	// commit rather than a name to create — the same shape as `tagReadForcing`.
	gitReadOnlyForcingFlags = []string{
		"--list", "-l", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at",
		"--show-current", "--sort", "--format", "--column", "--ignore-case", "--omit-empty",
	}

	// gitBranchListingFlags are the `git branch` flags that only decorate a listing. A flag
	// outside this set (create, delete, rename, copy, upstream, force) is not read-only.
	gitBranchListingFlags = map[string]bool{
		"-a": true, "--all": true, "-r": true, "--remotes": true, "-v": true, "-vv": true,
		"--verbose": true, "--no-color": true, "--color": true, "--no-column": true,
		"--no-abbrev": true, "--abbrev": true,
	}
)

// prodReadOnlyAllowed reports whether a prod form is the one the operator's limit of 2027-01-02
// loosens: the command in its clean view (redirect targets removed) is a read-only prod command,
// and no redirect target names a prod path. A redirect target is a write, so it stays operator.
func prodReadOnlyAllowed(env map[string]string, argv, cleanArgv []string) bool {
	if ProdForm(env, cleanArgv) == "" || !ProdReadOnly(env, cleanArgv) {
		return false
	}
	for _, arg := range argv {
		if prodPath.MatchString(arg) && !containsString(cleanArgv, arg) {
			return false
		}
	}
	return true
}

// ProdReadOnly reports whether a command ProdForm grades "prod" is one a manager may answer
// under the operator's limit of 2027-01-02.
func ProdReadOnly(env map[string]string, argv []string) bool {
	if len(argv) == 0 || env["BRANCH"] == "prod" {
		return false
	}
	switch path.Base(argv[0]) {
	case nukeProdWrapper:
		return nukeProdReadOnlyKubectl(argv)
	case "git":
		for _, arg := range argv {
			if arg == "BRANCH=prod" || strings.HasSuffix(arg, "=prod") ||
				strings.HasSuffix(arg, "=production") {
				return false
			}
		}
		for i := 1; i < len(argv); i++ {
			if argv[i] == "prod" && strings.HasPrefix(argv[i-1], "-") {
				return false
			}
		}
		return prodCheckoutReadOnlyGit(argv)
	}
	return false
}

// nukeProdReadOnlyKubectl reports whether a `kubectlnukeprod` invocation only reads.
func nukeProdReadOnlyKubectl(argv []string) bool {
	args := argv[1:]
	values := make(map[int]bool, len(args))
	for i, arg := range args {
		if kubectlValueFlags[arg] {
			values[i+1] = true
		}
	}
	positional := make([]string, 0, len(args))
	for i, arg := range args {
		if values[i] || strings.HasPrefix(arg, "-") {
			continue
		}
		positional = append(positional, arg)
	}
	if len(positional) == 0 {
		return false
	}
	verb := positional[0]
	if strings.Contains(verb, "$") || strings.Contains(verb, "__SUBST__") {
		return false
	}
	if !kubectlReadOnlyVerbs[verb] {
		return false
	}
	if valueHasExpansion(args, values) {
		return false
	}
	rawValue, rawIndex, hasRaw := kubectlRawPath(args)
	for i, arg := range args {
		if i == rawIndex && hasRaw {
			// The one expansion the rule allows is the query string of a Prometheus raw path.
			continue
		}
		if strings.Contains(arg, "$") || strings.Contains(arg, "__SUBST__") {
			return false
		}
	}
	if hasRaw && (verb != "get" || !prometheusRawAllowed(rawValue)) {
		return false
	}
	// Any operand naming a secret is a secret read, whatever the verb.
	for _, operand := range positional[1:] {
		if operand == "secret" || operand == "secrets" || strings.HasPrefix(operand, "secret/") {
			return false
		}
	}
	// `-o yaml` / `-o json` and every output other than wide/name can dump a whole object.
	return kubectlReadOnlyOutput(args, values)
}

// kubectlRawPath returns the `--raw` value, its index and whether the flag is present.
func kubectlRawPath(args []string) (string, int, bool) {
	for i, arg := range args {
		if arg == "--raw" {
			if i+1 < len(args) {
				return args[i+1], i + 1, true
			}
			return "", -1, true
		}
		if strings.HasPrefix(arg, "--raw=") {
			return strings.TrimPrefix(arg, "--raw="), i, true
		}
	}
	return "", -1, false
}

// prometheusRawAllowed reports whether a `--raw` path is a GET of the Prometheus query or rules
// API. The query string is split off first: the path must match literally.
func prometheusRawAllowed(raw string) bool {
	pathPart := raw
	if idx := strings.IndexByte(raw, '?'); idx >= 0 {
		pathPart = raw[:idx]
	}
	return prometheusRawPath.MatchString(pathPart)
}

// kubectlReadOnlyOutput reports whether every `-o` / `--output` value is on the read-only list.
func kubectlReadOnlyOutput(args []string, values map[int]bool) bool {
	for i := range values {
		if i < len(args) && i > 0 && (args[i-1] == "-o" || args[i-1] == "--output") {
			if !kubectlReadOnlyOutputs[args[i]] {
				return false
			}
		}
	}
	for _, arg := range args {
		switch {
		case arg == "-o" || arg == "--output":
			continue
		case strings.HasPrefix(arg, "-o="):
			if !kubectlReadOnlyOutputs[arg[3:]] {
				return false
			}
		case strings.HasPrefix(arg, "--output="):
			if !kubectlReadOnlyOutputs[strings.SplitN(arg, "=", 2)[1]] {
				return false
			}
		case strings.HasPrefix(arg, "-o") && !strings.HasPrefix(arg, "--"):
			if !kubectlReadOnlyOutputs[arg[2:]] {
				return false
			}
		}
	}
	return true
}

// prodCheckoutReadOnlyGit reports whether a git invocation is a read-only command in a `*-prod`
// checkout. The prod form must come from the checkout path in git's own arguments.
func prodCheckoutReadOnlyGit(argv []string) bool {
	inProd := false
	for _, arg := range argv[1:] {
		if prodPath.MatchString(arg) {
			inProd = true
			break
		}
	}
	if !inProd {
		return false
	}
	return gitReadOnlyInvocation(argv)
}

// gitReadOnlyInvocation reports whether a git invocation is provably read-only: a read-only
// subcommand, no config-injecting global option, no write-capable flag and no expansion.
func gitReadOnlyInvocation(argv []string) bool {
	for _, arg := range argv[1:] {
		if strings.Contains(arg, "$") || strings.Contains(arg, "__SUBST__") {
			return false
		}
	}
	i := 1
	for i < len(argv) && strings.HasPrefix(argv[i], "-") {
		arg := argv[i]
		switch {
		case arg == "-C" || arg == "--git-dir" || arg == "--work-tree" || arg == "--namespace":
			if i+1 >= len(argv) {
				return false
			}
			i += 2
		case strings.HasPrefix(arg, "--git-dir=") || strings.HasPrefix(arg, "--work-tree=") ||
			strings.HasPrefix(arg, "--namespace=") || strings.HasPrefix(arg, "--attr-source="):
			i++
		case arg == "--no-pager" || arg == "-P" || arg == "--paginate" ||
			arg == "--no-optional-locks" || arg == "--literal-pathspecs" ||
			arg == "--glob-pathspecs" || arg == "--noglob-pathspecs" ||
			arg == "--icase-pathspecs" || arg == "--no-replace-objects" ||
			arg == "--no-lazy-fetch":
			i++
		default:
			// `-c name=value`, `--config-env`, `--exec-path` and every other global option can
			// run a program or point git elsewhere.
			return false
		}
	}
	if i >= len(argv) {
		return false
	}
	sub := argv[i]
	args := argv[i+1:]
	if !gitReadOnlySubcommands[sub] {
		return false
	}
	if sub == "branch" {
		return branchListingOnly(args)
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "--output") || arg == "--ext-diff" || arg == "--textconv" {
			return false
		}
	}
	return true
}

// branchListingOnly reports whether `git branch` args put it in listing mode, so it cannot
// create, rename, copy, delete or set an upstream.
func branchListingOnly(args []string) bool {
	forcing := false
	operand := false
	for _, arg := range args {
		if containsString(gitReadOnlyForcingFlags, arg) {
			forcing = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if !gitBranchListingFlags[arg] && !strings.HasPrefix(arg, "--color=") &&
				!strings.HasPrefix(arg, "--sort=") && !strings.HasPrefix(arg, "--format=") &&
				!strings.HasPrefix(arg, "--column=") && !strings.HasPrefix(arg, "--abbrev=") {
				return false
			}
			continue
		}
		operand = true
	}
	return forcing || !operand
}
