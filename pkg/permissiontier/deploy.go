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
	// tradePattern matches the live-trade verbs and the write helper.
	tradePattern = regexp.MustCompile(`\btrade-(create|close|modify)\b|trading-api-write`)
)

// tradeTargets are the make targets that ship something.
var tradeTargets = map[string]bool{
	"buca": true, "apply": true, "deploy": true, "upload": true, "release": true,
}

// serviceVerbs are the first arguments that act on a running service.
var serviceVerbs = map[string]bool{
	"kickstart": true, "load": true, "unload": true, "bootout": true, "bootstrap": true,
	"restart": true, "stop": true, "start": true, "services": true,
}

// helmVerbs are the infra verbs that change a deployed system.
var helmVerbs = map[string]bool{
	"install": true, "upgrade": true, "uninstall": true, "delete": true,
	"apply": true, "destroy": true, "import": true,
}

// attentionWatcherRestart is the one documented no-ask restart.
const attentionWatcherRestart = "/com.bborbe.attention-watcher"

// ownDaemonLabels are the launchd labels of this machine's own daemons — the
// attention board and the wrapper, and the board's helper jobs. Restarting one
// is the operator's call, as installing it is (ownDaemonCasks). The labels are
// the ones `launchctl list` shows on this Mac; `com.bborbe.attention-controller`
// is the older spelling, kept so it stays the operator's.
var ownDaemonLabels = map[string]bool{
	"com.github.bborbe.attention-controller":       true,
	"com.github.bborbe.attention-approve-executor": true,
	"com.github.bborbe.attention-sc2-versions":     true,
	"com.bborbe.attention-controller":              true,
	"com.github.bborbe.claude-wrapper":             true,
}

// ownDaemonLabelPrefixes are the label prefixes of the helper jobs that belong
// to an own daemon: the board's logrotate and the wrapper's soak job.
var ownDaemonLabelPrefixes = []string{
	"com.github.bborbe.attention-controller-",
	"com.github.bborbe.claude-wrapper-",
}

// isOwnDaemonLabel reports whether label is one of the own daemons or one of
// their helper jobs.
func isOwnDaemonLabel(label string) bool {
	if ownDaemonLabels[label] {
		return true
	}
	for _, prefix := range ownDaemonLabelPrefixes {
		if strings.HasPrefix(label, prefix) && len(label) > len(prefix) {
			return true
		}
	}
	return false
}

// ownToolLabelPrefixes are the launchd label prefixes of this machine's own
// tools.
var ownToolLabelPrefixes = []string{"com.github.bborbe.", "com.bborbe."}

// isOtherOwnToolRestart reports whether args (the arguments after launchctl)
// are a kickstart of one of our own tools other than the two own daemons. The
// label is the last path component of the target (`gui/501/<label>`, `$UID`
// allowed in the domain); a label that carries an expansion or glob cannot be
// resolved and stays the operator's.
func isOtherOwnToolRestart(args []string) bool {
	if len(args) < 2 || args[0] != "kickstart" {
		return false
	}
	target := args[len(args)-1]
	label := target
	if slash := strings.LastIndex(target, "/"); slash >= 0 {
		label = target[slash+1:]
	}
	if label == "" || strings.ContainsAny(label, "$`*?[\\") {
		return false
	}
	if isOwnDaemonLabel(label) {
		return false
	}
	for _, prefix := range ownToolLabelPrefixes {
		if strings.HasPrefix(label, prefix) && len(label) > len(prefix) {
			return true
		}
	}
	return false
}

// TradeForm returns "live-trade" when the command names a live trading action, or "".
func TradeForm(argv []string) string {
	if tradePattern.MatchString(strings.Join(argv, " ")) {
		return "live-trade"
	}
	return ""
}

// DeployForm returns the form a deploy-shaped command takes, or "".
func DeployForm(env map[string]string, argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	name := path.Base(argv[0])
	args := argv[1:]

	switch name {
	case "make":
		targets := make([]string, 0, len(args))
		for _, arg := range args {
			if strings.HasPrefix(arg, "-") || strings.Contains(arg, "=") {
				continue
			}
			targets = append(targets, arg)
		}
		ships := false
		for _, target := range targets {
			if tradeTargets[target] {
				ships = true
				break
			}
		}
		if !ships {
			return ""
		}
		branch := env["BRANCH"]
		if branch == "" {
			for _, arg := range args {
				if strings.HasPrefix(arg, "BRANCH=") {
					branch = strings.SplitN(arg, "=", 2)[1]
					break
				}
			}
		}
		if branch != "dev" && branch != "develop" {
			// An unstated environment is prod.
			return "prod"
		}
		return ""

	case "launchctl", "systemctl", "brew":
		if len(args) == 0 || !serviceVerbs[args[0]] {
			return ""
		}
		if name == "launchctl" && args[0] == "kickstart" {
			if strings.HasSuffix(args[len(args)-1], attentionWatcherRestart) {
				// The one documented no-ask restart.
				return ""
			}
			if isOtherOwnToolRestart(args) {
				// A restart of one of our other tools goes to the manager;
				// the board and the wrapper stay the operator's.
				return ""
			}
		}
		return "service-restart"

	case "helm", "terraform", "tofu":
		for _, arg := range args {
			if helmVerbs[arg] {
				// The verb may follow a global flag (`terraform -chdir=prod apply`).
				return "prod"
			}
		}
		return ""

	case "sudo", "doas", "su":
		return "privilege"

	case "kill", "pkill", "killall":
		// Stops a running process; a pattern can hit a sibling's.
		return "service-restart"
	}
	return ""
}

// ownDaemonCasks are the Homebrew casks that install this machine's own daemons
// — the attention board and the wrapper. Installing, upgrading or reinstalling
// one replaces a running daemon the whole fleet depends on, so it is the
// operator's call, never a manager's.
var ownDaemonCasks = map[string]bool{
	"attention-controller": true,
	"claude-wrapper":       true,
}

// brewInstallVerbs are the Homebrew verbs that install or replace a cask.
var brewInstallVerbs = map[string]bool{
	"install": true, "upgrade": true, "reinstall": true,
}

// brewValueFlags are the Homebrew flags whose next argument is a value, not a
// cask operand: `brew upgrade --appdir /Applications` names no cask.
var brewValueFlags = map[string]bool{
	"--appdir": true, "--language": true, "--os": true, "--arch": true, "--cc": true,
	"--cache": true, "--prefix": true, "--repository": true, "--cellar": true,
}

// ownDaemonInstallForm returns "own-daemon-install" when a clean brew argv (the
// SegmentWordsClean view, redirect targets already removed) names one of our
// own daemon casks under install/upgrade/reinstall, "unverifiable" when an
// operand carries a shell expansion or glob the check cannot resolve, or ""
// otherwise.
//
// ⚠️ Only an explicit cask operand matches, never a substring: `brew info
// attention-controller` reads and stays manager, and `brew install --cask
// firefox` installs nothing of ours and stays manager. A cask may be spelled
// `--cask=<name>`, bare after `--cask`, or tap-qualified
// (`bborbe/tap/claude-wrapper` — matched on its basename), and a leading global
// flag before the verb (`brew --verbose upgrade …`) does not hide it.
//
// ⚠️ An expansion or glob (`$CASK`, `$(echo …)`, `claude-*`) could resolve to
// one of our casks, so it is unverifiable — the operator's, never a manager's.
// Only the three install verbs are rated; `brew info` and `brew --cache $X`
// keep their existing tier.
func ownDaemonInstallForm(argv []string) string {
	args, verbIndex, bad := ownDaemonBrewVerb(argv)
	if bad {
		return "unverifiable"
	}
	if verbIndex < 0 {
		return ""
	}
	if args[verbIndex] == "bundle" {
		// `brew bundle` / `brew bundle install` installs whatever the Brewfile
		// lists, which can include our casks; `brew bundle exec` runs a command.
		// Neither the Brewfile nor the command is visible here, so fail closed.
		sub := ""
		skipNext := false
		for _, arg := range args[verbIndex+1:] {
			if skipNext {
				skipNext = false
				continue
			}
			if arg == "-f" || arg == "--file" {
				skipNext = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			sub = arg
			break
		}
		switch sub {
		case "dump", "cleanup", "list", "check", "add", "remove":
			return ""
		default:
			return "unverifiable"
		}
	}
	if !brewInstallVerbs[args[verbIndex]] {
		return ""
	}
	formulaOnly := false
	for _, arg := range args[verbIndex+1:] {
		if arg == "--formula" || arg == "--formulae" {
			formulaOnly = true
			break
		}
	}
	sawOperand := false
	skipNext := false
	for _, arg := range args[verbIndex+1:] {
		if skipNext {
			skipNext = false
			continue
		}
		if brewValueFlags[arg] {
			skipNext = true
			continue
		}
		if arg == `\;` || arg == ";" || arg == "+" {
			// find -exec terminators are not cask operands.
			continue
		}
		if unsafeBrewOperand(arg) {
			return "unverifiable"
		}
		if arg == "--formula" || arg == "--formulae" {
			continue
		}
		candidate := arg
		if strings.HasPrefix(candidate, "--cask=") {
			candidate = strings.TrimPrefix(candidate, "--cask=")
		} else if strings.HasPrefix(candidate, "-") {
			continue
		}
		sawOperand = true
		if !formulaOnly && ownDaemonCasks[path.Base(candidate)] {
			return "own-daemon-install"
		}
	}
	// An operand-less `brew upgrade` (with or without --cask) upgrades every
	// outdated cask, including our own daemons. `--formula`/`--formulae` limits
	// it to formulae, which are not our casks.
	if args[verbIndex] == "upgrade" && !sawOperand && !formulaOnly {
		return "own-daemon-install"
	}
	return ""
}

// ownDaemonBrewVerb expands env, then returns the brew arguments and the index
// of the verb. bad reports a verb-position expansion (`brew $VERB …`) or an env
// split string this check cannot take apart.
func ownDaemonBrewVerb(argv []string) (args []string, verbIndex int, bad bool) {
	expanded, err := expandEnvArgv(argv)
	if err != nil {
		return nil, -1, true
	}
	if len(expanded) == 0 || path.Base(expanded[0]) != "brew" {
		return nil, -1, false
	}
	args = expanded[1:]
	skipNext := false
	for i, arg := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if brewValueFlags[arg] {
			skipNext = true
			continue
		}
		if unsafeBrewOperand(arg) {
			// A verb-position expansion (`brew $VERB …`) could resolve to install.
			return args, -1, true
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return args, i, false
	}
	return args, -1, false
}

// ownDaemonXargsForm reports an install verb xargs can complete with operands
// read from stdin: `echo attention-controller | xargs brew install` runs
// `brew install attention-controller` although the brew argv names no operand.
// A `--formula`/`--formulae` upgrade stays formulae-only and is not ours.
func ownDaemonXargsForm(argv []string) string {
	args, verbIndex, bad := ownDaemonBrewVerb(argv)
	if bad {
		return "unverifiable"
	}
	if verbIndex < 0 || !brewInstallVerbs[args[verbIndex]] {
		return ""
	}
	for _, arg := range args[verbIndex+1:] {
		if arg == "--formula" || arg == "--formulae" {
			return ""
		}
	}
	return "unverifiable"
}

// xargsValueFlags are the xargs options whose next argument is a value, not the
// command to run.
var xargsValueFlags = map[string]bool{
	"-n": true, "--max-args": true, "-P": true, "--max-procs": true,
	"-L": true, "--max-lines": true, "-s": true, "--max-chars": true,
	"-d": true, "--delimiter": true, "-E": true, "--eof": true,
	"-a": true, "--arg-file": true, "-I": true, "--replace": true,
	"-J": true, "--replace-str": true, "-R": true,
}

// ownDaemonUnsafeHeadForm fails closed when a command word is an expansion or
// glob that could resolve to brew — `timeout -s KILL $CMD install
// claude-wrapper` hides `$CMD` behind the wrapper's value flag — and the
// remaining words read like an own-daemon install if the word were brew.
func ownDaemonUnsafeHeadForm(argv []string) string {
	if len(argv) == 0 || envPattern.MatchString(argv[0]) || !couldBeBrewHead(argv[0]) {
		return ""
	}
	if ownDaemonInstallForm(append([]string{"brew"}, argv[1:]...)) != "" {
		return "unverifiable"
	}
	return ""
}

// findExecTokens are find's action flags that introduce a command word.
var findExecTokens = map[string]bool{
	"-exec": true, "-execdir": true, "-ok": true, "-okdir": true,
}

// findExecCommandAt reports whether argv[i] is the command word find runs
// after -exec/-execdir/-ok/-okdir, rather than a path/name operand of find.
func findExecCommandAt(argv []string, i int) bool {
	return i > 0 && findExecTokens[argv[i-1]]
}

// couldBeBrewHead reports whether a command word could resolve to `brew`: a
// literal `brew` basename (a path may carry expansions), an expansion, a
// bracket pattern (`[!x]rew`, `[[:alpha:]]rew`) or a `*`/`?` glob that matches
// `brew` (`br?w`, `bre*`, `*`). The literal `[`/`[[` test commands (also with
// a path) and a literal different basename (`ast-grep-runner.sh`) are not brew
// candidates, and a glob that cannot match `brew` (`a*`, `*.md`) is not one
// either.
func couldBeBrewHead(head string) bool {
	base := path.Base(head)
	if base == "[" || base == "[[" {
		return false
	}
	if base == "brew" {
		return true
	}
	if strings.ContainsAny(base, "$`") || strings.Contains(base, "__SUBST__") {
		return true
	}
	if strings.Contains(base, "[") {
		// Any bracket pattern whose literal prefix before the first glob or
		// bracket metacharacter is a prefix of `brew` could expand to brew
		// (`[!x]rew`, `[[:alpha:]]rew`, `br[eo]w`, `?r[e]w`, `br*[w]`); a
		// jq/glob expression like `.jobs[]` cannot.
		idx := strings.IndexAny(base, "*?[")
		return strings.HasPrefix("brew", base[:idx])
	}
	if !strings.ContainsAny(base, "*?") {
		return false
	}
	ok, err := path.Match(base, "brew")
	if err != nil {
		return true
	}
	return ok
}

// ownDaemonExpandedForm runs the own-daemon checks over the clean argv — the
// env-expanded, redirect-stripped view — so `env -S 'sh -c "brew upgrade"'`,
// `env -S 'xargs brew install'` and `env -S 'nohup brew upgrade'` reach the
// same wrapper, shell, xargs and interpreter analysis as a plain segment.
func ownDaemonExpandedForm(argv []string, depth int) string {
	if len(argv) == 0 {
		return ""
	}
	if form := ownDaemonInstallForm(argv); form != "" {
		return form
	}
	if form := ownDaemonUnsafeHeadForm(argv); form != "" {
		return form
	}
	base := path.Base(argv[0])
	if base == "xargs" {
		if cmd, ok := xargsCommand(argv); ok {
			if form := ownDaemonInstallForm(cmd); form != "" {
				return form
			}
			if form := ownDaemonXargsForm(cmd); form != "" {
				return form
			}
			if form := ownDaemonUnsafeHeadForm(cmd); form != "" {
				return form
			}
		}
	}
	if shells[base] {
		if idx := inlineProgramIndex(argv, "c", nil); idx >= 0 && idx < len(argv) {
			form, err := ClassifyBash(argv[idx], depth+1)
			if err != nil {
				return "unverifiable"
			}
			if form != "" {
				return form
			}
		}
		return ""
	}
	if interpreters[base] {
		index := inlineProgramIndex(argv, "ce", []string{"--eval"})
		if index >= 0 && index < len(argv) {
			if form := scanText(argv[index]); form != "" {
				return form
			}
		}
	}
	if base == "find" || wrappers[base] {
		for i := 1; i < len(argv); i++ {
			if form := ownDaemonInstallForm(argv[i:]); form != "" {
				return form
			}
			if (base != "find" || findExecCommandAt(argv, i)) &&
				ownDaemonUnsafeHeadForm(argv[i:]) != "" {
				return "unverifiable"
			}
			if cmd, ok := xargsCommand(argv[i:]); ok {
				if form := ownDaemonInstallForm(cmd); form != "" {
					return form
				}
				if form := ownDaemonXargsForm(cmd); form != "" {
					return form
				}
				if form := ownDaemonUnsafeHeadForm(cmd); form != "" {
					return form
				}
			}
			if shells[path.Base(argv[i])] {
				if idx := inlineProgramIndex(argv[i:], "c", nil); idx >= 0 && idx < len(argv)-i {
					form, err := ClassifyBash(argv[i+idx], depth+1)
					if err != nil {
						return "unverifiable"
					}
					if form != "" {
						return form
					}
				}
			}
		}
	}
	return ""
}

// xargsCommand returns the command argv an xargs invocation runs, and whether
// argv starts with xargs at all.
func xargsCommand(argv []string) ([]string, bool) {
	if len(argv) == 0 || path.Base(argv[0]) != "xargs" {
		return nil, false
	}
	args := argv[1:]
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return args[i+1:], true
		}
		if strings.HasPrefix(arg, "-") {
			if xargsValueFlags[arg] && i+1 < len(args) {
				i++
			}
			continue
		}
		return args[i:], true
	}
	return nil, true
}

// unsafeBrewOperand reports whether an argument carries a shell expansion,
// glob or substitution whose value this check cannot resolve.
func unsafeBrewOperand(arg string) bool {
	if strings.Contains(arg, "__SUBST__") {
		return true
	}
	return strings.ContainsAny(arg, "$`*?[]{}()\\")
}
