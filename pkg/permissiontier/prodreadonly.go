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
//   - a `kubectlnukeprod` invocation whose verb is on the read-only allow list, with a closed
//     set of read-only flags, no secret operand, no full dump and `--raw` only for a GET of the
//     Prometheus query or rules API;
//   - a read-only `git` invocation whose own arguments name a `*-prod` checkout.
//
// Every other prod form — `BRANCH=prod`/`BRANCH=production`, `kubectlprod`, `kubectlsmallprod`,
// a `*-prod` path on any other command, a mutating verb, a secret read, an unknown flag, an
// expansion the check cannot resolve, a redirect into a prod path — stays operator tier.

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
	// the API server's service or pod proxy to the Prometheus query or rules API. The proxy
	// target must be a Prometheus (or VictoriaMetrics) service or pod — a proxy path to any
	// other service is not the Prometheus API. The query string is split off before the match,
	// so an expansion there (`?query=$Q`) is allowed.
	prometheusRawPath = regexp.MustCompile(
		`^/api/v1/namespaces/[a-z0-9][a-z0-9-]*/(services|pods)/(prometheus|victoriametrics)(-[a-z0-9]+)*(:[0-9]+)?/proxy/api/v1/(query|query_range|series|labels|label/[A-Za-z_][A-Za-z0-9_]*/values|rules|alerts)$`)

	// kubectlReadOnlyValueFlags are the kubectl flags that take a value and are accepted on the
	// read-only prod path. A flag outside the value and boolean sets is refused: the classifier
	// cannot read what it does, so the call stays operator tier.
	//
	// ⚠️ Connection and credential overrides (`--server`, `--kubeconfig`, `--context`, `--token`,
	// `--as`, `--user`, `--cluster`, `--certificate-authority`, `--client-certificate`,
	// `--client-key`, `--tls-server-name`) and `--cache-dir` are NOT here: they can point kubectl
	// at another server or credential, or write into a directory.
	kubectlReadOnlyValueFlags = map[string]bool{
		"-n": true, "--namespace": true, "-o": true, "--output": true,
		"-l": true, "--selector": true, "-c": true, "--container": true,
		"--request-timeout": true,
		"--field-selector":  true, "--sort-by": true, "--tail": true, "--since": true,
		"--since-time": true, "--limit-bytes": true, "--max-log-requests": true,
		"--pod-running-timeout": true, "--chunk-size": true,
		"--raw": true,
		"--verbs": true, "--api-group": true, "--categories": true,
	}

	// kubectlReadOnlyBoolFlags are the boolean kubectl flags accepted on the read-only prod path.
	kubectlReadOnlyBoolFlags = map[string]bool{
		"-A": true, "--all-namespaces": true, "--show-labels": true, "--no-headers": true,
		"--ignore-not-found": true, "-w": true, "--watch": true, "--watch-only": true,
		"--show-kind": true, "--show-managed-fields": true, "--timestamps": true,
		"--previous": true, "-p": true, "--containers": true,
		"--namespaced": true, "--client": true, "--short": true,
	}

	// gitReadOnlySubcommands are the git subcommands the prod-checkout rule allows: metadata
	// only. `show`, `diff` and `blame` print file contents (a committed secret included), and
	// `log` is allowed only without a content-printing flag — see gitLogContentFlags.
	gitReadOnlySubcommands = map[string]bool{
		"status": true, "log": true, "branch": true,
		"rev-parse": true, "describe": true, "ls-files": true,
	}

	// gitLogContentFlags are the `git log` flags that print file contents (patches, pickaxe
	// output, word diffs, merge diffs), so a committed secret would show. `log` carrying one
	// stays operator.
	gitLogContentFlags = []string{
		"-p", "-u", "--patch", "--patch-with-raw", "--patch-with-stat", "--cc", "--raw",
		"--combined", "--remerge-diff", "--diff-merges", "--full-diff",
		"--unified", "--binary", "--check",
		"--word-diff", "--color-words", "--ext-diff", "--textconv", "-S", "-G", "-L",
	}

	// gitReadOnlyForcingFlags put `git branch` in listing mode, so an operand is a pattern or a
	// commit rather than a name to create — the same shape as `tagReadForcing`. Decorating
	// flags (`--sort`, `--format`, `--column`, `--ignore-case`, `--omit-empty`) do NOT force a
	// listing: `git branch --omit-empty foo` creates branch foo, as `git tag --omit-empty v5`
	// creates the tag (measured against git 2026-12-06).
	gitReadOnlyForcingFlags = []string{
		"--list", "-l", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at",
		"--show-current",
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
// and no redirect target names a prod path or an expansion. A redirect target is a write, so it
// stays operator.
func prodReadOnlyAllowed(env map[string]string, argv, cleanArgv []string) bool {
	if ProdForm(env, cleanArgv) == "" || !prodReadOnlyWrapped(env, cleanArgv) {
		return false
	}
	// The master view must be the read-only prod command too: the clean view is a different
	// parse (`env -S` splits a string into words, `env -u FOO GIT_…=x` strips to the command),
	// so a form allowed only by the clean view is not what the shell runs as seen.
	if ProdForm(env, argv) == "" || !prodReadOnlyWrapped(env, argv) {
		return false
	}
	cleanCounts := make(map[string]int, len(cleanArgv))
	for _, arg := range cleanArgv {
		cleanCounts[arg]++
	}
	for _, arg := range argv {
		if cleanCounts[arg] > 0 {
			cleanCounts[arg]--
			continue
		}
		// This word is a redirect target: in argv, absent from the clean view.
		if prodPath.MatchString(arg) || strings.Contains(arg, "$") ||
			strings.Contains(arg, "__SUBST__") || strings.ContainsAny(arg, "*?[") {
			return false
		}
	}
	return true
}

// prodReadOnlyWrapped reports whether a prod command is read-only, unwrapping a leading
// passthrough wrapper (`ionice kubectlnukeprod -n prod get pods`, `nice -n 5 kubectlnukeprod …`,
// `timeout 8 …`). Only a known wrapper in argv[0] is unwrapped; the first non-option word after
// it is the wrapped program, and an env assignment in between refuses (it can point the tool
// elsewhere).
func prodReadOnlyWrapped(env map[string]string, argv []string) bool {
	if ProdReadOnly(env, argv) {
		return true
	}
	if len(argv) == 0 {
		return false
	}
	if durationPattern.MatchString(argv[0]) {
		// A wrapper suffix at its duration operand (`timeout 8 kubectlnukeprod -n prod get pods`
		// checked at the `8` suffix).
		return prodReadOnlyWrapped(env, argv[1:])
	}
	if !wrappers[path.Base(argv[0])] || path.Base(argv[0]) == "watch" {
		// watch re-parses its command through `sh -c` (`watch 'git …; …'`); the segmentForm
		// watch handler classifies that string, and this unwrap must not vouch for it.
		return false
	}
	for i := 1; i < len(argv); i++ {
		if envPattern.MatchString(argv[i]) {
			return false
		}
		if strings.HasPrefix(argv[i], "-") || durationPattern.MatchString(argv[i]) {
			continue
		}
		return prodReadOnlyWrapped(env, argv[i:])
	}
	return false
}

// ProdReadOnly reports whether a command ProdForm grades "prod" is one a manager may answer
// under the operator's limit of 2027-01-02.
func ProdReadOnly(env map[string]string, argv []string) bool {
	if len(argv) == 0 || env["BRANCH"] == "prod" || env["BRANCH"] == "production" {
		return false
	}
	// Any leading environment assignment refuses the read-only prod path: an env variable can
	// point the tool at another config, credential or loader (`GIT_*`, `KUBE*`, `HOME`,
	// `LD_PRELOAD`, `DYLD_*`, `BASH_ENV`, `PAGER`, proxy/TLS), and the classifier cannot read
	// every consumer's environment.
	if len(env) > 0 {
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
//
// ⚠️ The flags are a closed set: an unknown flag is refused, because a value-taking flag the
// classifier does not know shifts its value into the verb position (`--context get delete pod x`
// runs `delete`), and a rendering flag can dump a whole object.
func nukeProdReadOnlyKubectl(argv []string) bool {
	args := argv[1:]
	verb := kubectlVerbGuess(args)
	if verb == "" || strings.Contains(verb, "$") || strings.Contains(verb, "__SUBST__") ||
		!kubectlReadOnlyVerbs[verb] {
		return false
	}
	positional := make([]string, 0, len(args))
	outputs := make([]string, 0, 2)
	rawValue, rawSeen, rawIndex := "", false, -1
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		name, value, attached := kubectlFlag(arg)
		// `-f` is `--follow` (boolean) on `logs` and `--filename` (value) on `get`/`describe`;
		// `--filename` reads the objects from a file, bypassing the secret/ConfigMap operand
		// check, so it stays operator. `-f` on any verb other than `logs` is refused too.
		if name == "-f" {
			if verb == "logs" && !attached {
				continue
			}
			return false
		}
		if name == "--filename" || name == "--follow" {
			if name == "--follow" && verb == "logs" && !attached {
				continue
			}
			return false
		}
		if name == "--raw" {
			if rawSeen {
				return false
			}
			rawSeen = true
			if attached {
				rawValue, rawIndex = value, i
				continue
			}
			if i+1 >= len(args) {
				return false
			}
			rawValue, rawIndex = args[i+1], i+1
			i++
			continue
		}
		if kubectlReadOnlyBoolFlags[name] && !attached {
			continue
		}
		if !kubectlReadOnlyValueFlags[name] {
			return false
		}
		if !attached {
			if i+1 >= len(args) {
				return false
			}
			value = args[i+1]
			i++
		}
		if name == "-o" || name == "--output" {
			outputs = append(outputs, value)
		}
	}
	if len(positional) == 0 || positional[0] != verb {
		return false
	}
	for i, arg := range args {
		if rawSeen && i == rawIndex {
			continue
		}
		if strings.Contains(arg, "$") || strings.Contains(arg, "__SUBST__") {
			return false
		}
	}
	if rawSeen && (verb != "get" || !prometheusRawAllowed(rawValue)) {
		return false
	}
	for _, operand := range positional[1:] {
		if kubectlOperandNamesSecret(operand) {
			return false
		}
		if verb == "describe" && kubectlOperandNamesConfigMap(operand) {
			// `kubectl describe configmap` prints the ConfigMap data values.
			return false
		}
	}
	for _, output := range outputs {
		if !kubectlReadOnlyOutputs[output] {
			return false
		}
	}
	return true
}

// kubectlVerbGuess returns the first positional word of a kubectl argv, skipping the values of
// the known value flags, so the verb-specific `-f` rule (follow on `logs`, filename elsewhere)
// can be applied before the flags are parsed.
func kubectlVerbGuess(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return arg
		}
		name, _, attached := kubectlFlag(arg)
		if !kubectlReadOnlyValueFlags[name] {
			// A flag before the verb whose meaning depends on the verb (`-p` is `--previous`
			// on `logs` and `--patch` on `patch`; `-f` is `--follow` or `--filename`) could
			// shift the verb position (`-p logs patch …` runs `patch`). Only a known value
			// flag is skipped; any other flag before the verb refuses the guess.
			return ""
		}
		if !attached {
			i++
		}
	}
	return ""
}

// kubectlFlag splits one flag word into its name and an attached value (`-o=wide`, `-owide`,
// `--output=wide`).
func kubectlFlag(arg string) (string, string, bool) {
	if strings.HasPrefix(arg, "--") {
		if idx := strings.IndexByte(arg, '='); idx >= 0 {
			return arg[:idx], arg[idx+1:], true
		}
		return arg, "", false
	}
	if len(arg) >= 3 && arg[2] == '=' {
		return arg[:2], arg[3:], true
	}
	if len(arg) > 2 && kubectlReadOnlyValueFlags[arg[:2]] {
		return arg[:2], arg[2:], true
	}
	return arg, "", false
}

// kubectlOperandNamesSecret reports whether a kubectl resource operand names a secret — `secret`,
// `secrets`, `secret/x`, `secrets/x`, `pods,secrets` and the qualified forms included.
func kubectlOperandNamesSecret(operand string) bool {
	for _, item := range strings.Split(operand, ",") {
		lower := strings.ToLower(strings.TrimSpace(item))
		if lower == "secret" || lower == "secrets" ||
			strings.HasPrefix(lower, "secret/") || strings.HasPrefix(lower, "secrets/") ||
			strings.HasPrefix(lower, "secret.") || strings.HasPrefix(lower, "secrets.") {
			return true
		}
	}
	return false
}

// kubectlOperandNamesConfigMap reports whether a kubectl resource operand names a ConfigMap — a
// ConfigMap's data can hold credentials, and `describe` prints the values.
func kubectlOperandNamesConfigMap(operand string) bool {
	for _, item := range strings.Split(operand, ",") {
		lower := strings.ToLower(strings.TrimSpace(item))
		if lower == "configmap" || lower == "configmaps" || lower == "cm" ||
			strings.HasPrefix(lower, "configmap/") || strings.HasPrefix(lower, "configmaps/") ||
			strings.HasPrefix(lower, "cm/") || strings.HasPrefix(lower, "configmap.") ||
			strings.HasPrefix(lower, "configmaps.") || strings.HasPrefix(lower, "cm.") {
			return true
		}
	}
	return false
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
// subcommand, no config-injecting global option, no write-capable flag, no expansion and no
// credential path (including behind a `<rev>:` object prefix, `HEAD:.env`).
func gitReadOnlyInvocation(argv []string) bool {
	for _, arg := range argv[1:] {
		if strings.Contains(arg, "$") || strings.Contains(arg, "__SUBST__") {
			return false
		}
		if gitArgSecretHits(arg) {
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
	for _, arg := range args {
		if strings.HasPrefix(arg, "--output") {
			return false
		}
	}
	if sub == "branch" {
		return branchListingOnly(args)
	}
	if sub == "log" {
		return logMetadataOnly(args)
	}
	if sub == "status" {
		return statusMetadataOnly(args)
	}
	for _, arg := range args {
		if arg == "--ext-diff" || arg == "--textconv" {
			return false
		}
	}
	return true
}

// gitStatusLongFlags are the `git status` long flags that print only working-tree metadata.
// `--verbose` (the diff of the changes) is deliberately absent, as is every flag not listed:
// an unknown flag is refused.
var gitStatusLongFlags = map[string]bool{
	"--short": true, "--branch": true, "--porcelain": true, "--long": true,
	"--untracked-files": true, "--ignored": true, "--ignore-submodules": true,
	"--no-renames": true, "--renames": true, "--find-renames": true, "--find-copies": true,
	"--ahead-behind": true, "--no-ahead-behind": true, "--show-stash": true,
	"--column": true, "--no-column": true, "--color": true, "--no-color": true,
}

// gitStatusLongFlagPrefixes are the value-carrying forms of the metadata flags above.
var gitStatusLongFlagPrefixes = []string{
	"--porcelain=", "--untracked-files=", "--ignored=", "--ignore-submodules=",
	"--color=", "--column=", "--find-renames=", "--find-copies=",
}

// statusMetadataOnly reports whether `git status` args print only the working-tree state:
// `-v` / `--verbose` prints the diff of the changes (file contents), so it stays operator.
// Short flags are checked as clusters, so `-sv` (`-s -v`) is refused too.
func statusMetadataOnly(args []string) bool {
	for _, arg := range args {
		if arg == "-u" || arg == "-uno" || arg == "-unormal" || arg == "-uall" {
			continue
		}
		if strings.HasPrefix(arg, "--") {
			if gitStatusLongFlags[arg] || hasAnyPrefix(arg, gitStatusLongFlagPrefixes) {
				continue
			}
			return false
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			for _, r := range arg[1:] {
				if !strings.ContainsRune("sbzM", r) {
					return false
				}
			}
			continue
		}
		// A pathspec operand narrows the listing; it prints no file contents.
	}
	return true
}

// hasAnyPrefix reports whether s starts with one of prefixes.
func hasAnyPrefix(s string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// logMetadataOnly reports whether `git log` args print no file contents: a patch, pickaxe or
// word-diff flag would show a committed secret. Short flags are checked as clusters, so `-up`
// (`-u -p`) and `-U0` are refused too.
func logMetadataOnly(args []string) bool {
	for _, arg := range args {
		if arg == "--show-signature" || strings.HasPrefix(arg, "--show-signature=") ||
			strings.Contains(arg, "%G") {
			// Signature verification runs `gpg.program` from config (worker-writable).
			return false
		}
		if strings.HasPrefix(arg, "--") {
			for _, flag := range gitLogContentFlags {
				if strings.HasPrefix(flag, "--") &&
					(arg == flag || strings.HasPrefix(arg, flag+"=") || strings.HasPrefix(arg, flag)) {
					return false
				}
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			// short clusters: -p, -u, -U0, -up, -m, -c, -S…, -G…, -L…
			if strings.ContainsAny(arg[1:], "puUSGLmc") {
				return false
			}
		}
	}
	return true
}

// containsAppendingWrapper reports whether tokens name a wrapper that appends arguments at run
// time (`xargs`, `parallel`), at any position.
func containsAppendingWrapper(tokens []string) bool {
	for _, tok := range tokens {
		switch path.Base(tok) {
		case "xargs", "parallel":
			return true
		}
	}
	return false
}

// kubectlVerb reports whether word is a kubectl verb — a mutation, apply, or a read-only verb.
func kubectlVerb(word string) bool {
	return kubectlMutations[word] || word == "apply" || kubectlReadOnlyVerbs[word]
}

// isEnvExport reports whether a segment exports an environment variable that could change what
// a later segment runs (git config or home directory). The classifier reads the environment of
// one segment at a time, so an exported GIT_*/HOME/XDG_CONFIG_HOME set in an earlier segment is
// invisible to the next.
// envVarInjects reports whether an environment variable can change what a read-only prod
// command does: git config or a program (`GIT_*`, `HOME`, `XDG_CONFIG_HOME`, `PAGER`,
// `LESSOPEN`), kubectl's cluster, credential or proxy (`KUBE*`, proxy and TLS variables).
func envVarInjects(name string) bool {
	if strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "KUBE") ||
		strings.HasPrefix(name, "DYLD_") {
		return true
	}
	switch name {
	case "HOME", "XDG_CONFIG_HOME", "PAGER", "LESSOPEN", "LESSCLOSE",
		"PATH", "IFS", "CDPATH", "ENV", "BASH_ENV", "SHELLOPTS", "BASHOPTS", "ZDOTDIR",
		"LD_PRELOAD", "LD_LIBRARY_PATH", "PYTHONPATH", "PERL5LIB", "NODE_OPTIONS", "RUBYOPT",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "all_proxy", "no_proxy",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE":
		return true
	}
	return false
}

// functionBodyExport reports an environment assignment to an injecting variable anywhere in the
// operands of a keyword-headed segment (`function f { export GIT_CONFIG_PARAMETERS=… }`), where
// the keyword is the head so isEnvExport never reads the `export` word.
func functionBodyExport(args []string) bool {
	for i, arg := range args {
		if isEnvExport(arg, args[i+1:]) {
			return true
		}
		if envPattern.MatchString(arg) && envVarInjects(strings.SplitN(arg, "=", 2)[0]) {
			return true
		}
	}
	return false
}

// envSplitNeedsEnvPrefix reports whether an `env -S` split string begins with env options
// (after leading whitespace or an assignment), so classifying it needs the `env ` prefix for
// the options to be stripped.
func envSplitNeedsEnvPrefix(split string) bool {
	toks, err := splitWords(split)
	if err != nil {
		return true
	}
	for _, tok := range toks {
		if envPattern.MatchString(tok) {
			continue
		}
		return strings.HasPrefix(tok, "-")
	}
	return false
}

// escapeCommentHashes backslash-escapes a `#` at a word start outside quotes: env splits its
// -S string without shell comments, so `env -S 'git … log --format # -p'` passes `#` and `-p`
// to git, and re-reading the string as shell text must not drop the words after the `#`.
func escapeCommentHashes(s string) string {
	var b strings.Builder
	var quote byte
	prev := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
			prev = c
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			b.WriteByte(c)
		case '\\':
			b.WriteByte(c)
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case '#':
			if prev == 0 || prev == ' ' || prev == '\t' || prev == '\n' ||
				prev == ';' || prev == '|' || prev == '&' || prev == '(' || prev == ')' {
				b.WriteString(`\#`)
			} else {
				b.WriteByte(c)
			}
		default:
			b.WriteByte(c)
		}
		prev = c
	}
	return b.String()
}

// shellWordRest returns the segment text after its first shell word (quotes and backslash
// escapes respected), so a loop body's own quoting survives the bound-word substitution.
func shellWordRest(seg string) string {
	i := 0
	for i < len(seg) {
		c := seg[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			return seg[i:]
		case c == '\'':
			k := indexByteFrom(seg, '\'', i+1)
			if k < 0 {
				return ""
			}
			i = k + 1
		case c == '"':
			k, err := skipDouble(seg, i+1)
			if err != nil {
				return ""
			}
			i = k
		case c == '\\':
			i += 2
		default:
			i++
		}
	}
	return ""
}

// dequotedShellText returns s with single/double quotes and backslashes removed, so a flag
// spelled `--ra''w` or `--ra\w` is seen as `--raw` by a cheap pre-check.
func dequotedShellText(s string) string {
	if !strings.ContainsAny(s, "'\"\\") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'', '"':
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// unquotedGlob reports a `*`, `?` or `[` that bash would treat as a glob — one outside quotes and
// not backslash-escaped. A quoted glob (`branch --list 'fix/*'`, a `--raw` query string with `?`)
// is literal and is not reported. Fail closed: an unterminated quote or trailing backslash cannot
// be masked reliably, so it reports true.
func unquotedGlob(segment string) bool {
	var out strings.Builder
	i := 0
	for i < len(segment) {
		c := segment[i]
		switch {
		case c == '\\':
			if i+1 >= len(segment) {
				return true
			}
			out.WriteString("xx")
			i += 2
		case c == '\'':
			k := indexByteFrom(segment, '\'', i+1)
			if k < 0 {
				return true
			}
			out.WriteString(strings.Repeat("x", k+1-i))
			i = k + 1
		case c == '"':
			k, err := skipDouble(segment, i+1)
			if err != nil {
				return true
			}
			out.WriteString(strings.Repeat("x", k-i))
			i = k
		case hasPrefixAt(segment, i, "${"):
			_, k, err := readBalanced(segment, i+2, '{', '}')
			if err != nil {
				return true
			}
			out.WriteString(strings.Repeat("x", k-i))
			i = k
		case c == '*' || c == '?' || c == '[':
			return true
		default:
			out.WriteByte(c)
			i++
		}
	}
	return false
}

// aliasUnverifiable reports an alias definition that redefines a program the classifier reasons
// about with extra arguments (`alias git='git -c core.fsmonitor=/tmp/x'`, `alias bash='bash
// --rcfile /tmp/x'`), or whose value is a git invocation carrying a config/program-injecting
// global option. Such an alias changes what the bare command runs.
func aliasUnverifiable(arg string) bool {
	name, value := arg, ""
	if idx := strings.IndexByte(arg, '='); idx >= 0 {
		name, value = arg[:idx], arg[idx+1:]
	}
	if strings.TrimSpace(value) == "" {
		return false
	}
	// The value may be compound (`echo x; git -c core.fsmonitor=…`, `then git -c …`): every
	// segment is checked, not only the first word.
	lex, err := Lex(value)
	if err != nil {
		return true
	}
	for _, seg := range lex.Segments {
		words, err := splitWords(seg)
		if err != nil {
			return true
		}
		for len(words) > 0 && keywordWords[words[0]] {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		if aliasSegmentUnverifiable(name, words) {
			return true
		}
	}
	return false
}

// aliasSegmentUnverifiable reports one command of an alias value that redefines a program the
// classifier reasons about with extra arguments, or is a git invocation carrying a
// config/program-injecting global option.
func aliasSegmentUnverifiable(name string, fields []string) bool {
	// Skip leading wrapper words (`timeout -s KILL 8`, `nice -n 5`, `env -u FOO`) and their
	// option values to the wrapped program.
	program := -1
	for i := 0; i < len(fields); {
		w := fields[i]
		if envPattern.MatchString(w) {
			if envVarInjects(strings.SplitN(w, "=", 2)[0]) {
				return true
			}
			i++
			continue
		}
		if strings.HasPrefix(w, "-") || durationPattern.MatchString(w) {
			i++
			continue
		}
		base := path.Base(w)
		if wrappers[base] {
			i++
			for i < len(fields) {
				f := fields[i]
				if envPattern.MatchString(f) {
					if envVarInjects(strings.SplitN(f, "=", 2)[0]) {
						return true
					}
					i++
					continue
				}
				if strings.HasPrefix(f, "-") {
					if passthroughValueFlags[base][f] ||
						(base == "env" && (f == "-u" || f == "-C" || f == "-P" || f == "--unset" || f == "--chdir")) {
						i += 2
						continue
					}
					i++
					continue
				}
				if durationPattern.MatchString(f) {
					i++
					continue
				}
				break
			}
			continue
		}
		program = i
		break
	}
	if program < 0 {
		return false
	}
	first := path.Base(fields[program])
	if name == first && program < len(fields)-1 &&
		(first == "git" || shells[first] || interpreters[first] || strings.HasPrefix(first, "kubectl")) {
		return true
	}
	if first == "git" {
		for _, f := range fields[program+1:] {
			if f == "-c" || f == "--config-env" || f == "--exec-path" || f == "--attr-source" ||
				strings.HasPrefix(f, "--config-env=") || strings.HasPrefix(f, "--exec-path=") ||
				strings.HasPrefix(f, "--attr-source=") {
				return true
			}
		}
	}
	if (shells[first] || interpreters[first]) && program < len(fields)-1 {
		// `alias g='bash --rcfile /tmp/x'`: a shell or interpreter with arguments runs them.
		return true
	}
	return false
}

// watchCommand returns the command string watch runs through `sh -c`: its non-option arguments
// joined with spaces. watch re-parses that string as shell, so a quoted `;` or backtick starts
// another command.
func watchCommand(args []string) (string, bool) {
	valueFlags := map[string]bool{"-n": true, "--interval": true, "-q": true, "--equexit": true}
	words := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if len(words) == 0 {
			if arg == "--" {
				words = append(words, args[i+1:]...)
				break
			}
			if valueFlags[arg] {
				i++
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
		}
		words = append(words, arg)
	}
	if len(words) == 0 {
		return "", false
	}
	return strings.Join(words, " "), true
}

func isEnvExport(head string, args []string) bool {
	if head == "set" || head == "shopt" {
		// `set -a` / `set -ea` / `set -o allexport` / `shopt -o -s allexport` exports every
		// later assignment, including a GIT_* or HOME set in a later segment.
		for i, arg := range args {
			if arg == "allexport" ||
				(arg == "-o" && i+1 < len(args) && args[i+1] == "allexport") {
				return true
			}
			if (strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "+")) && !strings.HasPrefix(arg, "--") {
				if strings.ContainsRune(arg[1:], 'a') {
					return true
				}
			}
		}
		return false
	}
	if head != "export" && head != "declare" && head != "typeset" {
		return false
	}
	for _, arg := range args {
		name := strings.TrimLeft(arg, "-")
		if strings.Contains(name, "=") {
			// `NAME=value`: the variable name is literal; only its name decides. An
			// expansion-named export (`export $X=…`) names a variable this check cannot see.
			key := strings.SplitN(name, "=", 2)[0]
			if strings.Contains(key, "$") || strings.Contains(key, "__SUBST__") {
				return true
			}
			if envVarInjects(key) {
				return true
			}
			continue
		}
		if strings.Contains(name, "$") || strings.Contains(name, "__SUBST__") {
			// An expansion-named export (`X=HOME=/tmp/x; export $X`) sets a variable this check
			// cannot see.
			return true
		}
		if envVarInjects(name) {
			return true
		}
	}
	return false
}

// rawExpansionUnquoted reports whether a segment passes a word-splitting expansion to `--raw`.
// The shell word-splits an unquoted `$Q`, so a value containing whitespace injects extra
// arguments (a second `--raw`, `--server`, `--token`) and the raw GET could read anything. A
// quoted expansion stays one word, except `"$@"` and `"${@}"`/`"${a[@]}"`, which split even in
// double quotes. Fail closed: an unterminated quote returns true. Scoped to segments carrying
// `--raw`: no other command reads this exemption.
func rawExpansionUnquoted(seg string) bool {
	if !strings.Contains(seg, "--raw") && !strings.Contains(dequotedShellText(seg), "--raw") {
		return false
	}
	var words []string
	var unquoted []bool
	var cur strings.Builder
	curDollar := false
	started := false
	flush := func() {
		words = append(words, cur.String())
		unquoted = append(unquoted, curDollar)
		cur.Reset()
		curDollar = false
	}
	i := 0
	for i < len(seg) {
		c := seg[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			if started {
				flush()
				started = false
			}
			i++
		case c == '\'':
			started = true
			end := indexByteFrom(seg, '\'', i+1)
			if end < 0 {
				return true
			}
			cur.WriteString(seg[i+1 : end])
			i = end + 1
		case c == '"':
			started = true
			j := i + 1
			closed := false
			for j < len(seg) {
				if seg[j] == '\\' && j+1 < len(seg) {
					cur.WriteByte(seg[j+1])
					j += 2
					continue
				}
				if seg[j] == '$' && j+1 < len(seg) && seg[j+1] == '@' {
					// `"$@"` word-splits into separate words even inside double quotes.
					return true
				}
				if seg[j] == '$' && j+1 < len(seg) && seg[j+1] == '{' {
					end := strings.IndexByte(seg[j:], '}')
					if end < 0 {
						return true
					}
					inner := seg[j+2 : j+end]
					if strings.HasPrefix(inner, "@") || strings.Contains(inner, "[@]") {
						// `"${@}"`, `"${@:1}"` and `"${arr[@]}"` word-split too.
						return true
					}
				}
				if seg[j] == '"' {
					closed = true
					j++
					break
				}
				cur.WriteByte(seg[j])
				j++
			}
			if !closed {
				return true
			}
			i = j
		case c == '\\':
			started = true
			if i+1 >= len(seg) {
				return true
			}
			cur.WriteByte(seg[i+1])
			i += 2
		default:
			started = true
			if c == '$' {
				curDollar = true
			}
			cur.WriteByte(c)
			i++
		}
	}
	if started {
		flush()
	}
	for i := 0; i+1 < len(words); i++ {
		if words[i] == "--raw" && unquoted[i+1] {
			return true
		}
	}
	for i := 0; i < len(words); i++ {
		if strings.HasPrefix(words[i], "--raw=") && unquoted[i] {
			return true
		}
	}
	return false
}

// gitArgSecretHits reports whether a git argument names a credential path, directly or behind a
// `<rev>:` object prefix (`HEAD:.env`, `:.env`, `HEAD:keys/id_rsa`).
func gitArgSecretHits(arg string) bool {
	if secretPathHits(arg) || GlobHitsSecret(arg) {
		return true
	}
	if idx := strings.IndexByte(arg, ':'); idx >= 0 {
		rest := arg[idx+1:]
		if secretPathHits(rest) || GlobHitsSecret(rest) {
			return true
		}
	}
	return false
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
