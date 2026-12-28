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

// ownDaemonInstallForm returns "own-daemon-install" when a brew install,
// upgrade or reinstall names one of our own daemon casks, "unverifiable" when
// the verb or an operand carries a shell expansion or glob the check cannot
// resolve, or "" otherwise.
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
func ownDaemonInstallForm(args []string, redirects []string) string {
	redirectSet := make(map[string]bool, len(redirects))
	for _, target := range redirects {
		redirectSet[target] = true
	}
	verbIndex := -1
	for i, arg := range args {
		if unsafeBrewOperand(arg) {
			return "unverifiable"
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		verbIndex = i
		break
	}
	if verbIndex < 0 || !brewInstallVerbs[args[verbIndex]] {
		return ""
	}
	sawOperand := false
	formulaOnly := false
	skipNext := false
	for _, arg := range args[verbIndex+1:] {
		if skipNext {
			skipNext = false
			continue
		}
		if redirectSet[arg] {
			// A redirect target is not a cask operand: `brew upgrade >/dev/null`
			// names no cask.
			continue
		}
		if isRedirect, bare := brewRedirectToken(arg); isRedirect {
			if bare {
				skipNext = true
			}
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
			formulaOnly = true
			continue
		}
		candidate := arg
		if strings.HasPrefix(candidate, "--cask=") {
			candidate = strings.TrimPrefix(candidate, "--cask=")
		} else if strings.HasPrefix(candidate, "-") {
			continue
		}
		sawOperand = true
		if ownDaemonCasks[path.Base(candidate)] {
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

// brewRedirectToken reports whether arg is a shell redirect token, and whether
// it is a bare operator whose target is the next argument (`>` vs `>/dev/null`).
func brewRedirectToken(arg string) (isRedirect bool, bare bool) {
	match := redirectPattern.FindStringSubmatch(arg)
	if match == nil {
		return false, false
	}
	return true, match[2] == ""
}

// unsafeBrewOperand reports whether an argument carries a shell expansion,
// glob or substitution whose value this check cannot resolve.
func unsafeBrewOperand(arg string) bool {
	if strings.Contains(arg, "__SUBST__") {
		return true
	}
	return strings.ContainsAny(arg, "$`*?[]{}()\\")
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
	return deployForm(env, argv, nil)
}

// deployForm is DeployForm with the segment's redirect targets, so the own-daemon
// brew form can tell a redirect target from a cask operand.
func deployForm(env map[string]string, argv []string, redirects []string) string {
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

	case "brew":
		if form := ownDaemonInstallForm(args, redirects); form != "" {
			return form
		}
		if len(args) == 0 || !serviceVerbs[args[0]] {
			return ""
		}
		return "service-restart"

	case "launchctl", "systemctl":
		if len(args) == 0 || !serviceVerbs[args[0]] {
			return ""
		}
		if name == "launchctl" && args[0] == "kickstart" &&
			strings.HasSuffix(args[len(args)-1], attentionWatcherRestart) {
			// The one documented no-ask restart.
			return ""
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
