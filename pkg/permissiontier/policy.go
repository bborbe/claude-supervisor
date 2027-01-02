// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"regexp"
	"strings"
)

// The operator-only class: the shapes that always reach the operator, never a manager.

var (
	// prodPath matches a `*-prod` path segment anywhere in an argument.
	prodPath = regexp.MustCompile(`(^|[/~])[\w.-]*-prod(/|$)`)
	// secretPathBase matches a credential file or directory wherever a token names it, except the
	// `.pem`/`.key` alternative (whose trailing-lookahead rule is applied by secretPathHits).
	//
	// ⚠️ A credential path is `secret` wherever a token names it — a `cat`/`head`/`ls` allowlist
	// entry must never be the tier of a read aimed at one. Measured 2026-11-18:
	// `cat ~/.claude/.credentials.json`, `head ~/.teamvault.json` and `ls ~/Library/Keychains`
	// all classified `allowlist`, and the server wrapper asks this same pattern, so the
	// goal-wrangler auto-allowed them. The directory forms match the directory itself as well
	// as anything under it.
	secretPathBase = regexp.MustCompile(
		`(^|[/~\s=])(\.ssh(/|$)|\.netrc\b|\.aws(/|$)|\.config/gh(/|\b|$)|\.kube(/|$)|` +
			`\.env[\w.-]*$|\.env\b|id_[A-Za-z0-9_-]+(\.pub)?$|\.npmrc\b|\.git-credentials\b|` +
			`\.pgpass\b|\.pypirc\b|\.docker/config\.json\b|\.gnupg(/|$)|\.vault-token\b|` +
			`application_default_credentials\.json|\.(bash|zsh|sh)_history\b|^/proc/|` +
			`/proc/\d+/environ|\.credentials\.json\b|\.teamvault\.json\b|` +
			`Library/Keychains(/|\b|$)|\.claude\.json\b)`)

	// pemKeyPattern finds the `.pem`/`.key` matches whose tail decides the lookahead.
	pemKeyPattern = regexp.MustCompile(`[\w-]\.(pem|key)\b`)
)

// pemKeyContinuation matches the tail that makes a `.pem`/`.key` a DIRECTORY rather than a
// credential file. RE2 has no negative lookahead, so the Python's `(?![.\w-]*/)` is applied as
// a post-check on the match instead of inside the pattern.
var pemKeyContinuation = regexp.MustCompile(`^[.\w-]*/`)

// prodWrappers are the kubectl aliases that target a prod cluster.
var prodWrappers = map[string]bool{
	"kubectlprod": true, "kubectlnukeprod": true, "kubectlsmallprod": true,
}

// devWrappers are the kubectl aliases that target a non-prod cluster.
var devWrappers = map[string]bool{
	"kubectlnukedev": true, "kubectldev": true, "kubectlsmalldev": true,
	"kubectlquant": true, "kubectlhell": true, "kubectlsun": true, "kubectlstaging": true,
}

// secretFiles are the credential files a glob could expand to.
var secretFiles = []string{
	"~/.netrc", "~/.pgpass", "~/.git-credentials", "~/.ssh/id_rsa", "~/.ssh/id_ed25519",
	"~/.ssh/id_ecdsa", "~/.aws/credentials", "~/.kube/config", "~/.docker/config.json",
	"~/.npmrc", ".env", "~/.pypirc", "~/.vault-token", "~/.config/gh/hosts.yml",
	"~/.config/gcloud/application_default_credentials.json", "~/.claude/.credentials.json",
	"~/.teamvault.json", "~/Library/Keychains", "~/.gnupg", "~/.kube",
}

// GlobHitsSecret reports whether a glob (`~/.netr?`, `~/.ss*/id_*`) could expand to a known
// credential file.
//
// `*` and `*.json` match everything, so a glob whose prefix before the first wildcard is
// shorter than three characters is not a secret — otherwise every `*.json` argument would be
// operator-tier.
func GlobHitsSecret(arg string) bool {
	first := strings.IndexAny(arg, "*?[")
	if first < 0 || first < 3 {
		return false
	}
	pattern := globToRegexp(arg)
	matcher, err := regexp.Compile("^(?:" + pattern + ")$")
	if err != nil {
		// An unbalanced `[` (the `[ -f x ]` test word) is literal to the shell too.
		return false
	}
	for _, file := range secretFiles {
		if matcher.MatchString(file) {
			return true
		}
	}
	return false
}

// globToRegexp turns a shell glob into an anchored RE2 pattern.
func globToRegexp(glob string) string {
	var out strings.Builder
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; c {
		case '*':
			out.WriteString(".*")
		case '?':
			out.WriteString(".")
		case '[':
			end := strings.IndexByte(glob[i:], ']')
			if end < 0 {
				out.WriteString(regexp.QuoteMeta("["))
				continue
			}
			out.WriteString(glob[i : i+end+1])
			i += end
		default:
			out.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return out.String()
}

// ProdForm returns "prod" when the segment targets a production system, or "".
func ProdForm(env map[string]string, argv []string) string {
	if env["BRANCH"] == "prod" || env["BRANCH"] == "production" {
		return "prod"
	}
	for _, arg := range argv {
		if arg == "BRANCH=prod" {
			return "prod"
		}
	}
	for _, arg := range argv {
		if strings.HasSuffix(arg, "=prod") || strings.HasSuffix(arg, "=production") {
			return "prod"
		}
	}
	// `-chdir=prod` / `--context=prod`, and the space-separated spelling.
	for i := 1; i < len(argv); i++ {
		if argv[i] == "prod" && strings.HasPrefix(argv[i-1], "-") {
			// `-n prod <kubectl verb>` is the kubectl namespace, not a prod directory — a wrapper
			// suffix checked at its option value (`timeout 8 kubectlnukeprod -n prod get pods` is
			// checked at the `8` and `-n` suffixes too) must not turn it prod on its own; the
			// kubectl wrapper or the dev wrapper's namespace check decides the form. Only the
			// kubectl wrapper itself (or a suffix fragment that starts at its `-n` flag or a
			// duration value) is exempt: a plain wrapper in front (`ionice kubectlnukeprod …`)
			// keeps the prod grade here, so a keyword-stripped wrapper that skips the suffix
			// loop (`then ionice kubectlnukeprod -n prod delete …`) cannot drop to manager.
			if (argv[i-1] == "-n" || argv[i-1] == "--namespace") &&
				i+1 < len(argv) && kubectlVerb(argv[i+1]) &&
				(argv[0] == "-n" || argv[0] == "--namespace" ||
					(!strings.HasPrefix(argv[0], "-") && strings.HasPrefix(path.Base(argv[0]), "kubectl")) ||
					durationPattern.MatchString(argv[0])) {
				continue
			}
			return "prod"
		}
	}
	for _, arg := range argv {
		if prodPath.MatchString(arg) {
			return "prod"
		}
	}
	if len(argv) > 0 && prodWrappers[path.Base(argv[0])] {
		return "prod"
	}
	return ""
}

// SecretForm returns "secret" when any argument names a credential path, or "".
func SecretForm(argv []string) string {
	for _, arg := range argv {
		if secretPathHits(arg) || GlobHitsSecret(arg) {
			return "secret"
		}
	}
	return ""
}

// secretPathHits reports whether arg names a credential path. A `.pem`/`.key` that continues
// into a path is a directory rather than a credential file, so that match alone does not count.
func secretPathHits(arg string) bool {
	if secretPathBase.MatchString(arg) {
		return true
	}
	for _, span := range pemKeyPattern.FindAllStringIndex(arg, -1) {
		if !pemKeyContinuation.MatchString(arg[span[1]:]) {
			return true
		}
	}
	return false
}
