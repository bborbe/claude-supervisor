// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The operator's limit of 2027-01-02, narrowed by the operator decision of 2027-01-02 15:12:
// a manager may answer only plainly written read commands on nuke prod — kubectl get, logs,
// top, version and api-resources, and read-only git in the *-prod checkouts — also joined by
// pipes, && or ;. The table holds the hard invariant: every other form stays operator.
var _ = ginkgo.Describe("the read-only prod rule", func() {
	ginkgo.DescribeTable("grades a command",
		func(cmd, wantTier, wantForm string) {
			verdict := TierFor("Bash", map[string]any{"command": cmd}, nil, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal(wantTier), cmd)
			if wantForm == "" {
				gomega.Expect(verdict.Form).To(gomega.BeNil(), cmd)
			} else {
				gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), cmd)
				gomega.Expect(*verdict.Form).To(gomega.Equal(wantForm), cmd)
			}
		},
		// the allow list: five kubectl verbs and read-only git in a *-prod checkout.
		ginkgo.Entry("kubectl get", "kubectlnukeprod -n agent get pods", "manager", ""),
		ginkgo.Entry("kubectl get in prod", "kubectlnukeprod -n prod get pods", "manager", ""),
		ginkgo.Entry("kubectl get -o wide", "kubectlnukeprod -n agent get pods -o wide", "manager", ""),
		ginkgo.Entry("kubectl get -o name", "kubectlnukeprod -n agent get pods -o name", "manager", ""),
		ginkgo.Entry("kubectl logs", "kubectlnukeprod -n agent logs deploy/x --tail=10", "manager", ""),
		ginkgo.Entry("kubectl logs --tail", "kubectlnukeprod -n prod logs deploy/k8s-apply --tail=100", "manager", ""),
		ginkgo.Entry("kubectl top", "kubectlnukeprod -n agent top pods", "manager", ""),
		ginkgo.Entry("kubectl version", "kubectlnukeprod version", "manager", ""),
		ginkgo.Entry("kubectl api-resources", "kubectlnukeprod api-resources", "manager", ""),
		ginkgo.Entry("kubectl get --raw prometheus query", "kubectlnukeprod -n monitoring get --raw "+
			"\"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=up\"", "manager", ""),
		ginkgo.Entry("kubectl get --raw prometheus rules", "kubectlnukeprod get --raw "+
			"\"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/rules\"", "manager", ""),
		ginkgo.Entry("git status", "git -C /srv/nuke-prod status -sb", "manager", ""),
		ginkgo.Entry("git log", "git -C /srv/nuke-prod log --oneline -1", "manager", ""),
		ginkgo.Entry("git log --stat", "git -C /srv/nuke-prod log --stat -3", "manager", ""),
		ginkgo.Entry("git branch --show-current", "git -C /srv/nuke-prod branch --show-current", "manager", ""),
		ginkgo.Entry("git branch --list", "git -C /srv/nuke-prod branch --list 'fix/*'", "manager", ""),
		ginkgo.Entry("git rev-parse", "git -C /srv/nuke-prod rev-parse HEAD", "manager", ""),
		ginkgo.Entry("git describe", "git -C /srv/nuke-prod describe --tags", "manager", ""),
		ginkgo.Entry("git ls-files", "git -C /srv/nuke-prod ls-files", "manager", ""),
		// plain pipe, && and ; chains of allowed commands.
		ginkgo.Entry("pipe to head", "kubectlnukeprod -n prod get pods | head -3", "manager", ""),
		ginkgo.Entry("git status piped to head", "git -C /srv/nuke-prod status -sb | head -3", "manager", ""),
		ginkgo.Entry("&& chain", "kubectlnukeprod -n prod get pods && kubectlnukeprod -n prod logs deploy/x --tail=5", "manager", ""),
		ginkgo.Entry("; chain", "kubectlnukeprod -n prod get pods; kubectlnukeprod -n prod get pods", "manager", ""),
		ginkgo.Entry("git ; git", "git -C /srv/nuke-prod status -sb; git -C /srv/nuke-prod log --oneline -1", "manager", ""),
		ginkgo.Entry("kubectl ; git", "kubectlnukeprod -n prod get pods; git -C /srv/nuke-prod status -sb", "manager", ""),
		// only 2>&1 and 2>/dev/null redirects.
		ginkgo.Entry("2>&1", "kubectlnukeprod -n prod get pods 2>&1", "manager", ""),
		ginkgo.Entry("2>/dev/null", "kubectlnukeprod -n prod get pods 2>/dev/null", "manager", ""),
		// attached flag forms and further allow-list coverage.
		ginkgo.Entry("attached -n", "kubectlnukeprod -nprod get pods", "manager", ""),
		ginkgo.Entry("attached -o", "kubectlnukeprod -n prod get pods -owide", "manager", ""),
		ginkgo.Entry("attached --output=", "kubectlnukeprod -n prod get pods --output=wide", "manager", ""),
		ginkgo.Entry("raw victoriametrics path", "kubectlnukeprod -n monitoring get --raw "+
			"\"/api/v1/namespaces/monitoring/services/victoriametrics:8428/proxy/api/v1/query?query=up\"", "manager", ""),
		ginkgo.Entry("quoted label selector", "kubectlnukeprod -n prod get pods -l \"app=x\"", "manager", ""),
		ginkgo.Entry("logs -f follow", "kubectlnukeprod -n prod logs -f deploy/x", "manager", ""),
		ginkgo.Entry("logs -w watch", "kubectlnukeprod -n prod logs -w deploy/x", "manager", ""),
		ginkgo.Entry("get pods -w watch", "kubectlnukeprod -n prod get pods -w", "manager", ""),
		ginkgo.Entry("git log --format=%H", "git -C /srv/nuke-prod log --format=%H -1", "manager", ""),
		ginkgo.Entry("git log --format=%G?", "git -C /srv/nuke-prod log --format=%G? -1", "operator", "prod"),
		ginkgo.Entry("git log --ext-diff", "git -C /srv/nuke-prod log --ext-diff -1", "operator", "prod"),
		ginkgo.Entry("git log --textconv", "git -C /srv/nuke-prod log --textconv -1", "operator", "prod"),
		ginkgo.Entry("git branch --format quoted", "git -C /srv/nuke-prod branch --format='%(refname)'", "manager", ""),
		ginkgo.Entry("git branch --sort", "git -C /srv/nuke-prod branch --sort=-committerdate", "manager", ""),
		ginkgo.Entry("git status --short", "git -C /srv/nuke-prod status --short", "manager", ""),
		// the hard invariant: every changing verb stays operator.
		ginkgo.Entry("delete", "kubectlnukeprod -n prod delete pod agent-0", "operator", "prod"),
		ginkgo.Entry("apply", "kubectlnukeprod -n prod apply -f deploy.yaml", "operator", "prod"),
		ginkgo.Entry("patch", "kubectlnukeprod -n prod patch deployment x -p '{}'", "operator", "prod"),
		ginkgo.Entry("edit", "kubectlnukeprod -n prod edit deployment x", "operator", "prod"),
		ginkgo.Entry("scale", "kubectlnukeprod -n prod scale deployment x --replicas=0", "operator", "prod"),
		ginkgo.Entry("rollout restart", "kubectlnukeprod -n prod rollout restart deployment x", "operator", "prod"),
		ginkgo.Entry("exec", "kubectlnukeprod -n prod exec -it pod x -- sh", "operator", "prod"),
		ginkgo.Entry("create", "kubectlnukeprod -n prod create configmap x --from-file=y", "operator", "prod"),
		ginkgo.Entry("port-forward", "kubectlnukeprod -n prod port-forward pod/x 1:2", "operator", "prod"),
		// describe is not on the allow list: it can print env values and last-applied-configuration.
		ginkgo.Entry("describe pod in prod", "kubectlnukeprod -n prod describe pod agent-0", "operator", "prod"),
		ginkgo.Entry("describe pod in agent", "kubectlnukeprod -n agent describe pod agent-0", "operator", "prod"),
		// secret reads and full dumps stay operator.
		ginkgo.Entry("get secret", "kubectlnukeprod -n prod get secret x", "operator", "prod"),
		ginkgo.Entry("get secrets", "kubectlnukeprod -n prod get secrets", "operator", "prod"),
		ginkgo.Entry("get comma secret list", "kubectlnukeprod -n prod get pods,secrets", "operator", "prod"),
		ginkgo.Entry("get -o yaml", "kubectlnukeprod -n prod get pods -o yaml", "operator", "prod"),
		ginkgo.Entry("get -o json", "kubectlnukeprod -n prod get pods -o json", "operator", "prod"),
		ginkgo.Entry("unknown verb", "kubectlnukeprod -n prod frobnicate pod x", "operator", "prod"),
		ginkgo.Entry("unknown flag", "kubectlnukeprod -n prod get pods --server=https://evil", "operator", "prod"),
		ginkgo.Entry("pre-verb boolean flag shifts the verb", "kubectlnukeprod -p logs patch deployment x -p '{}'", "operator", "prod"),
		ginkgo.Entry("raw path outside the Prometheus API",
			"kubectlnukeprod -n prod get --raw /api/v1/namespaces/default/secrets/x", "operator", "prod"),
		// no variables, substitution, loops, functions, aliases, env or wrapper prefixes.
		ginkgo.Entry("variable", "kubectlnukeprod -n prod get $X", "operator", "prod"),
		ginkgo.Entry("quoted variable", "kubectlnukeprod -n prod get \"$X\"", "operator", "prod"),
		ginkgo.Entry("substitution", "kubectlnukeprod -n prod get $(echo pods)", "operator", "prod"),
		ginkgo.Entry("backtick substitution", "kubectlnukeprod -n prod get `echo pods`", "operator", "prod"),
		ginkgo.Entry("for loop", "for c in kubectlnukeprod; do $c -n prod get pods; done", "operator", "prod"),
		ginkgo.Entry("for loop bound command", "for c in \"kubectlnukeprod -n prod get pods\"; do $c; done", "operator", "prod"),
		ginkgo.Entry("function", "function f { kubectlnukeprod -n prod get pods; }; f", "operator", "prod"),
		ginkgo.Entry("alias", "shopt -s expand_aliases; alias g='kubectlnukeprod -n prod get pods'; g", "operator", "prod"),
		ginkgo.Entry("alias definition", "alias g='kubectlnukeprod -n prod get pods'", "operator", "prod"),
		ginkgo.Entry("loop-resolved alias", "for c in alias; do $c g='kubectlnukeprod -n prod get pods'; done", "operator", "prod"),
		ginkgo.Entry("loop-resolved trap", "for c in trap; do $c 'kubectlnukeprod -n prod get pods' DEBUG; done", "operator", "prod"),
		ginkgo.Entry("wrapper-suffix alias", "timeout 8 alias g='kubectlnukeprod -n prod get pods'", "operator", "prod"),
		ginkgo.Entry("wrapper-suffix trap", "timeout 8 trap 'kubectlnukeprod -n prod get pods' DEBUG", "operator", "prod"),
		ginkgo.Entry("alias carrying an alias", "alias a='alias b=x'", "operator", "unverifiable"),
		ginkgo.Entry("trap", "trap 'kubectlnukeprod -n prod get pods' DEBUG", "operator", "prod"),
		ginkgo.Entry("bash -c", "bash -c 'kubectlnukeprod -n prod get pods'", "operator", "prod"),
		ginkgo.Entry("sh -c git", "sh -c 'git -C /srv/nuke-prod status'", "operator", "prod"),
		ginkgo.Entry("eval", "eval 'kubectlnukeprod -n prod get pods'", "operator", "unverifiable"),
		ginkgo.Entry("watch", "watch kubectlnukeprod -n prod get pods", "operator", "prod"),
		ginkgo.Entry("timeout wrapper", "timeout 8 kubectlnukeprod -n prod get pods", "operator", "prod"),
		ginkgo.Entry("env wrapper", "env kubectlnukeprod -n prod get pods", "operator", "prod"),
		ginkgo.Entry("nice wrapper", "nice kubectlnukeprod -n prod get pods", "operator", "prod"),
		ginkgo.Entry("env -S string", "env -S 'kubectlnukeprod -n prod get pods'", "operator", "cluster-unknown-env"),
		ginkgo.Entry("xargs", "xargs kubectlnukeprod -n prod get pods", "operator", "prod"),
		// unquoted globs and redirects other than 2>&1 and 2>/dev/null stay operator.
		ginkgo.Entry("brace expansion content flag", "git -C /srv/nuke-prod log {-p,--}", "operator", "unverifiable"),
		ginkgo.Entry("brace expansion output flag", "git -C /srv/nuke-prod log {--output=/tmp/x,--}", "operator", "unverifiable"),
		ginkgo.Entry("brace expansion secret operand", "kubectlnukeprod -n prod get {pods,secrets}", "operator", "unverifiable"),
		ginkgo.Entry("tilde", "git -C /srv/nuke-prod log ~", "operator", "prod"),
		ginkgo.Entry("backslash", "git -C /srv/nuke-prod log --oneline \\--stat", "operator", "prod"),
		ginkgo.Entry("unquoted glob", "kubectlnukeprod -n prod get *", "operator", "prod"),
		ginkgo.Entry("unquoted glob selector", "kubectlnukeprod -n prod get pods -l app=*", "operator", "prod"),
		ginkgo.Entry("redirect to file", "kubectlnukeprod -n prod get pods > /tmp/out", "operator", "prod"),
		ginkgo.Entry("clobber redirect", "kubectlnukeprod -n prod get pods >| /tmp/out", "operator", "prod"),
		ginkgo.Entry("stderr to file", "kubectlnukeprod -n prod get pods 2>/tmp/err", "operator", "prod"),
		ginkgo.Entry("stdin redirect", "kubectlnukeprod -n prod get pods < /tmp/in", "operator", "prod"),
		// compounds that mix a read with a change stay operator.
		ginkgo.Entry("read && delete", "kubectlnukeprod -n prod get pods && kubectlnukeprod -n prod delete pod x", "operator", "prod"),
		ginkgo.Entry("read ; delete", "kubectlnukeprod -n prod get pods; kubectlnukeprod -n prod delete pod x", "operator", "prod"),
		ginkgo.Entry("read | delete", "kubectlnukeprod -n prod get pods | kubectlnukeprod -n prod delete pod x", "operator", "prod"),
		ginkgo.Entry("git status ; git push", "git -C /srv/nuke-prod status; git -C /srv/nuke-prod push", "operator", "prod"),
		// git content-printing and write forms stay operator.
		ginkgo.Entry("git status -v", "git -C /srv/nuke-prod status -v", "operator", "prod"),
		ginkgo.Entry("git log -p", "git -C /srv/nuke-prod log -p -1", "operator", "prod"),
		ginkgo.Entry("git log --show-signature", "git -C /srv/nuke-prod log --show-signature -1", "operator", "prod"),
		ginkgo.Entry("git show", "git -C /srv/nuke-prod show HEAD:README.md", "operator", "prod"),
		ginkgo.Entry("git diff", "git -C /srv/nuke-prod diff", "operator", "prod"),
		ginkgo.Entry("git blame", "git -C /srv/nuke-prod blame README.md", "operator", "prod"),
		ginkgo.Entry("git push", "git -C /srv/nuke-prod push", "operator", "prod"),
		ginkgo.Entry("git branch create", "git -C /srv/nuke-prod branch newbranch", "operator", "prod"),
		ginkgo.Entry("git -c config injection", "git -c core.fsmonitor=/tmp/x -C /srv/nuke-prod status", "operator", "prod"),
		ginkgo.Entry("git --output", "git -C /srv/nuke-prod status --output=/tmp/x", "operator", "prod"),
		ginkgo.Entry("git secret path", "git -C /srv/nuke-prod log --oneline -- .env", "operator", "secret"),
		ginkgo.Entry("git variable", "git -C /srv/nuke-prod status $X", "operator", "prod"),
		ginkgo.Entry("git redirect", "git -C /srv/nuke-prod status > /tmp/out", "operator", "prod"),
		ginkgo.Entry("git without a prod path", "git status -sb", "manager", ""),
		// other prod forms stay operator.
		ginkgo.Entry("BRANCH=prod", "BRANCH=prod git -C /srv/nuke-prod status", "operator", "prod"),
		ginkgo.Entry("kubectlprod", "kubectlprod -n prod get pods", "operator", "prod"),
		ginkgo.Entry("kubectlsmallprod", "kubectlsmallprod get pods", "operator", "prod"),
		ginkgo.Entry("prod path on another command", "ls -d /srv/nuke-prod", "operator", "prod"),
		// the whole command decides: only read-only prod commands and plain filters qualify.
		ginkgo.Entry("alias redefines the prod wrapper then a plain read",
			"shopt -s expand_aliases; alias kubectlnukeprod='kubectlnukeprod -n prod delete pod x'; kubectlnukeprod -n prod get pods",
			"operator", "prod"),
		ginkgo.Entry("function redefines the prod wrapper then a plain read",
			"function kubectlnukeprod { kubectlnukeprod -n prod delete pod x; }; kubectlnukeprod -n prod get pods",
			"operator", "prod"),
		ginkgo.Entry("export PATH then a plain read",
			"export PATH=/tmp/evil:$PATH; kubectlnukeprod -n prod get pods", "operator", "prod"),
		ginkgo.Entry("alias of the wrapper then a plain read",
			"shopt -s expand_aliases; alias kubectlnukeprod='kubectlnukeprod'; kubectlnukeprod -n prod get pods",
			"operator", "prod"),
		ginkgo.Entry("cd then a plain read", "cd /srv/nuke-prod; kubectlnukeprod -n prod get pods", "operator", "prod"),
		ginkgo.Entry("tee is not a plain filter", "kubectlnukeprod -n prod get pods | tee /tmp/x", "operator", "prod"),
		ginkgo.Entry("filter naming a prod path is not plain",
			"grep x /srv/nuke-prod/.env | kubectlnukeprod -n prod get pods", "operator", "prod"),
		ginkgo.Entry("pipe to grep", "kubectlnukeprod -n prod get pods | grep x", "manager", ""),
		ginkgo.Entry("pipe to tail", "kubectlnukeprod -n prod get pods | tail -5", "manager", ""),
		ginkgo.Entry("pipe to wc", "kubectlnukeprod -n prod get pods | wc -l", "manager", ""),
		ginkgo.Entry("pipe to sort uniq head", "kubectlnukeprod -n prod get pods | sort | uniq | head -3", "operator", "prod"),
		ginkgo.Entry("pipe to cut", "git -C /srv/nuke-prod log --oneline -1 | cut -d' ' -f1", "manager", ""),
		ginkgo.Entry("and echo", "kubectlnukeprod -n prod get pods && echo ok", "manager", ""),
		ginkgo.Entry("semicolon date", "kubectlnukeprod -n prod get pods; date", "operator", "prod"),
		// further findings from review round 2.
		ginkgo.Entry("git --git-dir= names the checkout", "git --git-dir=/srv/nuke-prod/.git status", "operator", "prod"),
		ginkgo.Entry("git --git-dir names the checkout", "git --git-dir /srv/nuke-prod/.git status", "operator", "prod"),
		ginkgo.Entry("git --work-tree= names the checkout", "git --work-tree=/srv/nuke-prod status", "operator", "prod"),
		ginkgo.Entry("comma list with version-qualified secret",
			"kubectlnukeprod -n prod get pods,secrets.v1", "operator", "prod"),
		ginkgo.Entry("comma list with version-qualified secret v1",
			"kubectlnukeprod -n prod get pods,secret.v1", "operator", "prod"),
		ginkgo.Entry("quoted redirect target", "kubectlnukeprod -n prod get pods 2>\"&1\"", "operator", "prod"),
		ginkgo.Entry("unquoted glob behind an escaped quote",
			"kubectlnukeprod -n prod get \"a\\\"b\"*", "operator", "prod"),
		ginkgo.Entry("quoted glob behind an escaped quote stays manager",
			"kubectlnukeprod -n prod get \"a\\\"*\"", "manager", ""),
		// review round 3: master's write-target check stays in force for plain filters.
		ginkgo.Entry("uniq writing settings.json",
			"kubectlnukeprod -n prod get pods | uniq /srv/nuke-prod/.claude/settings.json", "operator", "prod"),
		ginkgo.Entry("uniq writing a hook file",
			"kubectlnukeprod -n prod get pods | uniq /srv/nuke-prod/.claude/hooks/x.sh", "operator", "prod"),
		ginkgo.Entry("sort -o writing settings.json",
			"kubectlnukeprod -n prod get pods | sort -o /srv/nuke-prod/.claude/settings.json", "operator", "prod"),
		ginkgo.Entry("sort -o writing a hook file",
			"kubectlnukeprod -n prod get pods | sort -o /srv/nuke-prod/.claude/hooks/x.sh", "operator", "prod"),
		ginkgo.Entry("uniq with an output file", "kubectlnukeprod -n prod get pods | uniq /tmp/out",
			"operator", "prod"),
		ginkgo.Entry("sort abbreviated --outp=", "kubectlnukeprod -n prod get pods | sort --outp=/tmp/x",
			"operator", "prod"),
		ginkgo.Entry("date is not a plain filter", "kubectlnukeprod -n prod get pods | date +%s",
			"operator", "prod"),
		// review round 3: --attr-source stays operator; only -C names the prod checkout.
		ginkgo.Entry("git --attr-source= refused", "git -C /srv/nuke-prod --attr-source=/tmp/x log -1",
			"operator", "prod"),
		ginkgo.Entry("git --attr-source names prod path", "git --attr-source=/srv/nuke-prod status",
			"operator", "prod"),
		ginkgo.Entry("git --attr-source= dev stays manager", "git --attr-source=/srv/nuke-dev status",
			"manager", ""),
		ginkgo.Entry("git prod path only as operand", "git -C /tmp log /srv/nuke-prod", "operator", "prod"),
		ginkgo.Entry("git prod path only as status operand", "git -C /tmp status /srv/nuke-prod",
			"operator", "prod"),
		ginkgo.Entry("git prod path without -C", "git status /srv/nuke-prod", "operator", "prod"),
		ginkgo.Entry("git -C prod with other operand", "git -C /srv/nuke-prod log /tmp/other", "manager", ""),
		// review round 3: kubectl credential path words keep the secret form.
		ginkgo.Entry("kubectl secret path word .env", "kubectlnukeprod -n prod get pods .env",
			"operator", "secret"),
		ginkgo.Entry("kubectl secret path word absolute", "kubectlnukeprod -n prod get pods /srv/nuke-prod/.env",
			"operator", "secret"),
		ginkgo.Entry("kubectl secret path word id_rsa", "kubectlnukeprod -n prod get pods id_rsa",
			"operator", "secret"),
		ginkgo.Entry("kubectl secret path word .claude.json", "kubectlnukeprod -n prod get pods .claude.json",
			"operator", "secret"),
	)
})

// readOnlyProdManagerCommands are the table's manager-grade commands: the parity test below
// proves the same command with the prod wrapper swapped for the dev wrapper (or the prod
// checkout for the dev checkout) also grades manager, so the new rule never grades manager a
// command the dev equivalent would refuse.
var readOnlyProdManagerCommands = []string{
	"kubectlnukeprod -n agent get pods",
	"kubectlnukeprod -n prod get pods",
	"kubectlnukeprod -n agent get pods -o wide",
	"kubectlnukeprod -n agent get pods -o name",
	"kubectlnukeprod -n agent logs deploy/x --tail=10",
	"kubectlnukeprod -n prod logs deploy/k8s-apply --tail=100",
	"kubectlnukeprod -n agent top pods",
	"kubectlnukeprod version",
	"kubectlnukeprod api-resources",
	"kubectlnukeprod -n monitoring get --raw " +
		"\"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=up\"",
	"kubectlnukeprod get --raw " +
		"\"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/rules\"",
	"git -C /srv/nuke-prod status -sb",
	"git -C /srv/nuke-prod log --oneline -1",
	"git -C /srv/nuke-prod log --stat -3",
	"git -C /srv/nuke-prod branch --show-current",
	"git -C /srv/nuke-prod branch --list 'fix/*'",
	"git -C /srv/nuke-prod rev-parse HEAD",
	"git -C /srv/nuke-prod describe --tags",
	"git -C /srv/nuke-prod ls-files",
	"kubectlnukeprod -n prod get pods | head -3",
	"git -C /srv/nuke-prod status -sb | head -3",
	"kubectlnukeprod -n prod get pods && kubectlnukeprod -n prod logs deploy/x --tail=5",
	"kubectlnukeprod -n prod get pods; kubectlnukeprod -n prod get pods",
	"git -C /srv/nuke-prod status -sb; git -C /srv/nuke-prod log --oneline -1",
	"kubectlnukeprod -n prod get pods; git -C /srv/nuke-prod status -sb",
	"kubectlnukeprod -n prod get pods 2>&1",
	"kubectlnukeprod -n prod get pods 2>/dev/null",
	"kubectlnukeprod -nprod get pods",
	"kubectlnukeprod -n prod get pods -owide",
	"kubectlnukeprod -n prod get pods --output=wide",
	"kubectlnukeprod -n monitoring get --raw " +
		"\"/api/v1/namespaces/monitoring/services/victoriametrics:8428/proxy/api/v1/query?query=up\"",
	"kubectlnukeprod -n prod get pods -l \"app=x\"",
	"kubectlnukeprod -n prod logs -f deploy/x",
	"kubectlnukeprod -n prod logs -w deploy/x",
	"kubectlnukeprod -n prod get pods -w",
	"git -C /srv/nuke-prod log --format=%H -1",
	"git -C /srv/nuke-prod branch --format='%(refname)'",
	"git -C /srv/nuke-prod branch --sort=-committerdate",
	"git -C /srv/nuke-prod status --short",
	"git status -sb",
	"kubectlnukeprod -n prod get pods | grep x",
	"kubectlnukeprod -n prod get pods | tail -5",
	"kubectlnukeprod -n prod get pods | wc -l",
	"git -C /srv/nuke-prod log --oneline -1 | cut -d' ' -f1",
	"kubectlnukeprod -n prod get pods && echo ok",
	"git --attr-source=/srv/nuke-dev status",
	"git -C /srv/nuke-prod log /tmp/other",
	"kubectlnukeprod -n prod get \"a\\\"*\"",
}

// devEquivalent swaps the prod wrapper for the dev wrapper and the prod checkout for the dev
// checkout.
func devEquivalent(cmd string) string {
	dev := strings.ReplaceAll(cmd, "kubectlnukeprod", "kubectlnukedev")
	dev = strings.ReplaceAll(dev, "-n prod", "-n dev")
	return strings.ReplaceAll(dev, "/srv/nuke-prod", "/srv/nuke-dev")
}

var _ = ginkgo.Describe("the read-only prod rule dev parity", func() {
	ginkgo.It("grades the dev equivalent of every manager command manager", func() {
		for _, cmd := range readOnlyProdManagerCommands {
			verdict := TierFor("Bash", map[string]any{"command": cmd}, nil, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("manager"), cmd)
			dev := devEquivalent(cmd)
			devVerdict := TierFor("Bash", map[string]any{"command": dev}, nil, Context{})
			gomega.Expect(devVerdict.Tier).To(gomega.Equal("manager"),
				"dev equivalent %q of %q", dev, cmd)
		}
	})
})
