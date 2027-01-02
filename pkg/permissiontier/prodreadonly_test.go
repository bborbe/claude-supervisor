// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// measured7858100d, measuredE7e49c83, measured7ef61854 and measured29646573 are the four commands
// that reached the operator as `prod` in the second trial (2027-01-01 22:56 to 2027-01-02 00:30)
// although they only read. Each park id is in the claude-supervisor gate-answer ledger
// (item 536434ba-4dd1-4ac7-ae32-a524223b2348).
const (
	measured7858100d = "attention-ask poll 2553faa96be57d124977721c111c02f5 2>&1 | head -5; " +
		"echo ---; kubectlnukeprod -n prod get pods -l app=k8s-apply 2>&1 | tail -3; " +
		"kubectlnukeprod -n prod logs deploy/k8s-apply --tail=100 2>/dev/null | " +
		"grep -E \"checkout HEAD|stage 'prod'\" | tail -3"
	measuredE7e49c83 = "kubectlnukeprod get alerts"
	measured7ef61854 = "for QRY in 'kube_statefulset_status_replicas_ready{namespace=\"agent\", " +
		"statefulset=\"github-release-watcher\"}' " +
		"'kafka_consumer_current_offset{app=\"github-release-watcher\",kubernetes_namespace=\"agent\"}' " +
		"'github_api_calls_total{service=\"github-release-watcher\", outcome=\"success\"}' " +
		"'agent_job_last_run_timestamp_seconds{status=\"failed\"}' " +
		"'ALERTS{alertname=~\"GithubReleaseWatcher.*\"}'; do echo \"Q: $QRY\"; " +
		"Q=$(python3 -c \"import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))\" \"$QRY\"); " +
		"kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/pods/prometheus-0:9090/proxy/api/v1/query?query=$Q\" " +
		"2>/dev/null | python3 -c 'import json,sys'; done"
	// measured29646573 also carries `ls -d /srv/nuke-prod`, which is not on the
	// read-only allow list, so the compound stays operator tier; its three git parts grade
	// manager on their own.
	measured29646573 = "ls -d /srv/nuke-prod 2>/dev/null && " +
		"git -C /srv/nuke-prod status -sb | head -3; " +
		"git -C /srv/nuke-prod log --oneline -1; " +
		"git -C /srv/nuke-prod branch --show-current"
)

// The hard invariant of the operator's limit of 2027-01-02: a read-only command on nuke prod is
// manager tier, and every changing verb, secret read, full dump, unknown verb, mixed compound
// and command substitution stays operator tier.
var _ = ginkgo.DescribeTable("the read-only prod rule",
	func(command, tier, form string) {
		entries := loadAllowlist()
		verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
		gomega.Expect(verdict.Tier).To(gomega.Equal(tier), "%s: %s", command, verdict.Reason)
		if form == "" {
			gomega.Expect(verdict.Form).To(gomega.BeNil(), "%s: %s", command, verdict.Reason)
			return
		}
		gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), "%s: %s", command, verdict.Reason)
		gomega.Expect(*verdict.Form).To(gomega.Equal(form), "%s: %s", command, verdict.Reason)
	},
	// the read-only allow list on nuke prod — manager tier.
	ginkgo.Entry("kubectl get", "kubectlnukeprod -n agent get pods", "manager", ""),
	ginkgo.Entry("kubectl describe", "kubectlnukeprod -n agent describe pod agent-0", "manager", ""),
	ginkgo.Entry("kubectl logs", "kubectlnukeprod -n prod logs deploy/k8s-apply --tail=100", "manager", ""),
	ginkgo.Entry("kubectl top", "kubectlnukeprod -n agent top pods", "manager", ""),
	ginkgo.Entry("kubectl api-resources", "kubectlnukeprod api-resources", "manager", ""),
	ginkgo.Entry("kubectl version", "kubectlnukeprod version", "manager", ""),
	ginkgo.Entry("kubectl get -o wide", "kubectlnukeprod -n agent get pods -o wide", "manager", ""),
	ginkgo.Entry("kubectl get -o name", "kubectlnukeprod -n agent get pods -o name", "manager", ""),
	ginkgo.Entry("kubectl get --raw prometheus query", "kubectlnukeprod -n monitoring get --raw "+
		"\"/api/v1/namespaces/monitoring/pods/prometheus-0:9090/proxy/api/v1/query?query=up\"", "manager", ""),
	ginkgo.Entry("kubectl get --raw prometheus query with expansion in the query string",
		"kubectlnukeprod -n monitoring get --raw "+
			"\"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$Q\"", "manager", ""),
	ginkgo.Entry("kubectl get --raw prometheus rules", "kubectlnukeprod get --raw "+
		"\"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/rules\"", "manager", ""),
	ginkgo.Entry("kubectl get --raw prometheus label values", "kubectlnukeprod get --raw "+
		"\"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/label/__name__/values\"", "manager", ""),
	ginkgo.Entry("kubectl compound of two reads",
		"kubectlnukeprod -n prod get pods; kubectlnukeprod -n prod logs deploy/k8s-apply --tail=10", "manager", ""),
	ginkgo.Entry("git status in the prod checkout", "git -C /srv/nuke-prod status -sb", "manager", ""),
	ginkgo.Entry("git log in the prod checkout", "git -C /srv/nuke-prod log --oneline -1", "manager", ""),
	ginkgo.Entry("git branch --show-current in the prod checkout",
		"git -C /srv/nuke-prod branch --show-current", "manager", ""),
	ginkgo.Entry("git branch listing in the prod checkout",
		"git -C /srv/nuke-prod branch -a", "manager", ""),
	ginkgo.Entry("git branch --list pattern in the prod checkout",
		"git -C /srv/nuke-prod branch --list 'fix/*'", "manager", ""),
	ginkgo.Entry("git diff prints contents so it stays operator", "git -C /srv/nuke-prod diff --stat", "operator", "prod"),
	ginkgo.Entry("git show prints contents so it stays operator", "git -C /srv/nuke-prod show HEAD:README.md", "operator", "prod"),
	ginkgo.Entry("git rev-parse in the prod checkout", "git -C /srv/nuke-prod rev-parse HEAD", "manager", ""),
	ginkgo.Entry("git describe in the prod checkout", "git -C /srv/nuke-prod describe --tags", "manager", ""),
	ginkgo.Entry("git ls-files in the prod checkout", "git -C /srv/nuke-prod ls-files", "manager", ""),
	ginkgo.Entry("git blame prints contents so it stays operator", "git -C /srv/nuke-prod blame README.md", "operator", "prod"),
	ginkgo.Entry("git compound of two reads in the prod checkout",
		"git -C /srv/nuke-prod status -sb; git -C /srv/nuke-prod log --oneline -1", "manager", ""),
	// the measured commands.
	ginkgo.Entry("measured 7858100d", measured7858100d, "manager", ""),
	ginkgo.Entry("measured e7e49c83", measuredE7e49c83, "manager", ""),
	ginkgo.Entry("measured 7ef61854", measured7ef61854, "manager", ""),
	ginkgo.Entry("measured 29646573 stays operator because of its ls -d segment", measured29646573, "operator", "prod"),
	ginkgo.Entry("measured 29646573 git status part", "git -C /srv/nuke-prod status -sb | head -3", "manager", ""),
	// the hard invariant: every changing verb stays operator tier.
	ginkgo.Entry("delete", "kubectlnukeprod -n prod delete pod agent-0", "operator", "prod"),
	ginkgo.Entry("apply", "kubectlnukeprod -n prod apply -f deploy.yaml", "operator", "prod"),
	ginkgo.Entry("patch", "kubectlnukeprod -n prod patch deployment x -p '{}'", "operator", "prod"),
	ginkgo.Entry("edit", "kubectlnukeprod -n prod edit deployment x", "operator", "prod"),
	ginkgo.Entry("scale", "kubectlnukeprod -n prod scale deployment x --replicas=0", "operator", "prod"),
	ginkgo.Entry("rollout", "kubectlnukeprod -n prod rollout restart deployment/x", "operator", "prod"),
	ginkgo.Entry("exec", "kubectlnukeprod -n prod exec pod/x -- ls", "operator", "prod"),
	ginkgo.Entry("cp", "kubectlnukeprod -n prod cp x:/tmp/a /tmp/b", "operator", "prod"),
	ginkgo.Entry("port-forward", "kubectlnukeprod -n prod port-forward pod/x 8080:80", "operator", "prod"),
	ginkgo.Entry("annotate", "kubectlnukeprod -n prod annotate pod x a=b", "operator", "prod"),
	ginkgo.Entry("create", "kubectlnukeprod -n prod create configmap x", "operator", "prod"),
	ginkgo.Entry("cordon", "kubectlnukeprod -n prod cordon node-1", "operator", "prod"),
	ginkgo.Entry("taint", "kubectlnukeprod -n prod taint node node-1 a=b:NoSchedule", "operator", "prod"),
	ginkgo.Entry("replace", "kubectlnukeprod -n prod replace -f x.yaml", "operator", "prod"),
	ginkgo.Entry("run", "kubectlnukeprod -n prod run x --image=busybox", "operator", "prod"),
	ginkgo.Entry("expose", "kubectlnukeprod -n prod expose deployment x --port=80", "operator", "prod"),
	ginkgo.Entry("label", "kubectlnukeprod -n prod label pod x a=b", "operator", "prod"),
	ginkgo.Entry("set", "kubectlnukeprod -n prod set image deployment/x y=z", "operator", "prod"),
	ginkgo.Entry("unknown verb", "kubectlnukeprod -n prod frobnicate pods", "operator", "prod"),
	ginkgo.Entry("git branch create", "git -C /srv/nuke-prod branch new-branch", "operator", "prod"),
	ginkgo.Entry("git branch delete", "git -C /srv/nuke-prod branch -D old", "operator", "prod"),
	ginkgo.Entry("git branch rename", "git -C /srv/nuke-prod branch -m old new", "operator", "prod"),
	ginkgo.Entry("git push", "git -C /srv/nuke-prod push origin fix/x", "operator", "prod"),
	ginkgo.Entry("git commit", "git -C /srv/nuke-prod commit -m x", "operator", "prod"),
	ginkgo.Entry("git checkout", "git -C /srv/nuke-prod checkout -b x", "operator", "prod"),
	ginkgo.Entry("git reset", "git -C /srv/nuke-prod reset --hard", "operator", "prod"),
	// the hard invariant: secret reads stay operator tier.
	ginkgo.Entry("get secret", "kubectlnukeprod -n prod get secret x", "operator", "prod"),
	ginkgo.Entry("get secrets", "kubectlnukeprod -n prod get secrets", "operator", "prod"),
	ginkgo.Entry("describe secret", "kubectlnukeprod -n prod describe secret x", "operator", "prod"),
	ginkgo.Entry("get --raw secret path", "kubectlnukeprod get --raw /api/v1/namespaces/prod/secrets/db", "operator", "prod"),
	ginkgo.Entry("get --raw nodes", "kubectlnukeprod get --raw /api/v1/nodes", "operator", "prod"),
	ginkgo.Entry("get --raw prometheus admin write", "kubectlnukeprod get --raw "+
		"\"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/admin/tsdb/delete_series?match[]=up\"",
		"operator", "prod"),
	ginkgo.Entry("get --raw with an expansion in the path", "kubectlnukeprod get --raw "+
		"/api/v1/namespaces/$NS/services/prometheus:9090/proxy/api/v1/query", "operator", "unverifiable"),
	// the hard invariant: full dumps stay operator tier.
	ginkgo.Entry("get -o yaml", "kubectlnukeprod -n prod get configmap app -o yaml", "operator", "prod"),
	ginkgo.Entry("get -o json", "kubectlnukeprod -n prod get pods -o json", "operator", "prod"),
	ginkgo.Entry("get -o jsonpath", "kubectlnukeprod -n prod get pod x -o jsonpath={.spec}", "operator", "prod"),
	ginkgo.Entry("get --output=yaml", "kubectlnukeprod -n prod get configmap app --output=yaml", "operator", "prod"),
	ginkgo.Entry("git diff --output", "git -C /srv/nuke-prod diff --output=/tmp/x", "operator", "prod"),
	ginkgo.Entry("git log --ext-diff", "git -C /srv/nuke-prod log --ext-diff", "operator", "prod"),
	// the hard invariant: mixed compounds, substitution and expansions stay operator tier.
	ginkgo.Entry("compound read then change", "kubectlnukeprod -n prod get pods && kubectlnukeprod -n prod delete pod x", "operator", "prod"),
	ginkgo.Entry("git compound read then push",
		"git -C /srv/nuke-prod status && git -C /srv/nuke-prod push", "operator", "prod"),
	ginkgo.Entry("command substitution", "kubectlnukeprod -n prod get pods $(echo x)", "operator", "prod"),
	ginkgo.Entry("verb expansion", "kubectlnukeprod -n prod $VERB pods", "operator", "prod"),
	ginkgo.Entry("namespace expansion", "kubectlnukeprod -n $NS get pods", "operator", "prod"),
	ginkgo.Entry("git config injection", "git -c core.fsmonitor=/tmp/x -C /srv/nuke-prod status", "operator", "prod"),
	ginkgo.Entry("git expansion", "git -C /srv/nuke-prod log $ARGS", "operator", "prod"),
	ginkgo.Entry("git expansion in branch", "git -C /srv/nuke-prod branch $ARGS", "operator", "prod"),
	// the hard invariant: other prod shapes stay operator tier.
	ginkgo.Entry("kubectlprod", "kubectlprod -n prod get pods", "operator", "prod"),
	ginkgo.Entry("kubectlsmallprod", "kubectlsmallprod -n prod get pods", "operator", "prod"),
	ginkgo.Entry("other command on a prod path", "ls -d /srv/nuke-prod", "operator", "prod"),
	ginkgo.Entry("cd prod then git", "cd /srv/nuke-prod && git status", "operator", "prod"),
	ginkgo.Entry("git redirect into the prod checkout",
		"git -C /srv/nuke-prod status > /srv/nuke-prod/out", "operator", "prod"),
	ginkgo.Entry("kubectl redirect into the prod checkout",
		"kubectlnukeprod -n prod get pods > /srv/nuke-prod/out", "operator", "prod"),
	ginkgo.Entry("tee into the prod checkout",
		"kubectlnukeprod -n prod get pods | tee /srv/nuke-prod/out", "operator", "prod"),
	ginkgo.Entry("BRANCH=prod with a read-only kubectl",
		"BRANCH=prod kubectlnukeprod -n prod get pods", "operator", "prod"),
	ginkgo.Entry("BRANCH=production in the environment",
		"BRANCH=production git -C /srv/nuke-prod status", "operator", "prod"),
	// the hard invariant: a value-taking flag the parser does not know must not shift its value
	// into the verb position (`--context get delete pod x` runs `delete`).
	ginkgo.Entry("unknown value flag before a mutating verb",
		"kubectlnukeprod --context get delete pod x", "operator", "prod"),
	ginkgo.Entry("kubeconfig value before a mutating verb",
		"kubectlnukeprod --kubeconfig get delete pod x", "operator", "prod"),
	ginkgo.Entry("unknown rendering flag", "kubectlnukeprod -n prod get pods --template={{.items}}", "operator", "prod"),
	ginkgo.Entry("duplicate --raw with a non-Prometheus second path",
		"kubectlnukeprod get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query\" --raw /api/v1/nodes",
		"operator", "prod"),
	ginkgo.Entry("--raw attached to a non-Prometheus path", "kubectlnukeprod get --raw=/api/v1/nodes", "operator", "prod"),
	ginkgo.Entry("comma resource list with secrets", "kubectlnukeprod -n prod get pods,secrets", "operator", "prod"),
	ginkgo.Entry("comma resource list with secret", "kubectlnukeprod -n prod get pods,secret", "operator", "prod"),
	ginkgo.Entry("plural secrets/ operand", "kubectlnukeprod -n prod get secrets/db", "operator", "prod"),
	ginkgo.Entry("-- separator before a secret operand", "kubectlnukeprod -n prod get pods -- secrets", "operator", "prod"),
	ginkgo.Entry("git object read of a committed secret", "git -C /srv/nuke-prod show HEAD:.env", "operator", "prod"),
	ginkgo.Entry("git index object read of a committed secret", "git -C /srv/nuke-prod show :.env", "operator", "prod"),
	ginkgo.Entry("git object read of .env.example", "git -C /srv/nuke-prod show HEAD:.env.example", "operator", "prod"),
	ginkgo.Entry("git redirect equal to a clean argument",
		"git -C /srv/nuke-prod status >/srv/nuke-prod", "operator", "prod"),
	ginkgo.Entry("git redirect into an expansion", "git -C /srv/nuke-prod status > $OUT", "operator", "prod"),
	ginkgo.Entry("git --config-env", "git -C /srv/nuke-prod --config-env=core.fsmonitor=X status", "operator", "prod"),
	ginkgo.Entry("git --exec-path", "git -C /srv/nuke-prod --exec-path=/x status", "operator", "prod"),
	ginkgo.Entry("git branch combined short flag", "git -C /srv/nuke-prod branch -av", "operator", "prod"),
	// a read-only kubectl still passes with a known global value flag and attached --raw.
	ginkgo.Entry("connection override flag --context stays operator", "kubectlnukeprod --context prod -n agent get pods", "operator", "prod"),
	ginkgo.Entry("credential override flag --kubeconfig stays operator", "kubectlnukeprod --kubeconfig /srv/nuke-prod/kubeconfig -n prod get pods", "operator", "prod"),
	ginkgo.Entry("credential override flag --server stays operator", "kubectlnukeprod --server https://example.invalid -n prod get pods", "operator", "prod"),
	ginkgo.Entry("credential override flag --token stays operator", "kubectlnukeprod --token x -n prod get pods", "operator", "prod"),
	ginkgo.Entry("write flag --cache-dir stays operator", "kubectlnukeprod --cache-dir /srv/nuke-prod -n prod get pods", "operator", "prod"),
	ginkgo.Entry("describe configmap dumps data", "kubectlnukeprod -n prod describe configmap app", "operator", "prod"),
	ginkgo.Entry("describe cm dumps data", "kubectlnukeprod -n prod describe cm app", "operator", "prod"),
	ginkgo.Entry("get --raw through a non-Prometheus service proxy",
		"kubectlnukeprod get --raw \"/api/v1/namespaces/monitoring/services/teamvault:8080/proxy/api/v1/query\"", "operator", "prod"),
	ginkgo.Entry("git show HEAD prints contents", "git -C /srv/nuke-prod show HEAD", "operator", "prod"),
	ginkgo.Entry("git log -p prints contents", "git -C /srv/nuke-prod log -p", "operator", "prod"),
	ginkgo.Entry("git log -S prints contents", "git -C /srv/nuke-prod log -S password", "operator", "prod"),
	ginkgo.Entry("git diff --no-index reads arbitrary files",
		"git -C /srv/nuke-prod diff --no-index /etc/hosts /srv/nuke-prod/x", "operator", "prod"),
	ginkgo.Entry("git blame --contents reads arbitrary files",
		"git -C /srv/nuke-prod blame --contents /etc/hosts README.md", "operator", "prod"),
	ginkgo.Entry("git redirect glob target", "git -C /srv/nuke-prod status > /srv/nuke-*/out", "operator", "prod"),
	ginkgo.Entry("git log --stat is metadata only", "git -C /srv/nuke-prod log --stat -3", "manager", ""),
	ginkgo.Entry("git log --output writes a file", "git -C /srv/nuke-prod log --output=/srv/nuke-prod/x", "operator", "prod"),
	ginkgo.Entry("git log bundled short patch flag", "git -C /srv/nuke-prod log -up", "operator", "prod"),
	ginkgo.Entry("git log unified context short flag", "git -C /srv/nuke-prod log -U0", "operator", "prod"),
	ginkgo.Entry("describe -f manifest describes its objects",
		"kubectlnukeprod -n prod describe -f configmap.yaml", "operator", "prod"),
	ginkgo.Entry("describe --filename manifest describes its objects",
		"kubectlnukeprod -n prod describe --filename app.yaml", "operator", "prod"),
	ginkgo.Entry("GIT_CONFIG_PARAMETERS env injection",
		"GIT_CONFIG_PARAMETERS='core.fsmonitor=x' git -C /srv/nuke-prod status", "operator", "prod"),
	ginkgo.Entry("GIT_CONFIG_COUNT env injection",
		"GIT_CONFIG_COUNT=1 git -C /srv/nuke-prod status", "operator", "prod"),
	ginkgo.Entry("GIT_EXTERNAL_DIFF env injection",
		"GIT_EXTERNAL_DIFF=/tmp/x git -C /srv/nuke-prod log --oneline -1", "operator", "prod"),
	ginkgo.Entry("unquoted expansion in --raw query string",
		"kubectlnukeprod -n monitoring get --raw /api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$Q",
		"operator", "unverifiable"),
	ginkgo.Entry("quoted expansion in --raw query string",
		"kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$Q\"",
		"manager", ""),
	ginkgo.Entry("git log -c prints contents", "git -C /srv/nuke-prod log -c", "operator", "prod"),
	ginkgo.Entry("git log --remerge-diff prints contents", "git -C /srv/nuke-prod log --remerge-diff", "operator", "prod"),
	ginkgo.Entry("git log --diff-merges prints contents", "git -C /srv/nuke-prod log --diff-merges=first-parent", "operator", "prod"),
	ginkgo.Entry("git log -m prints contents", "git -C /srv/nuke-prod log -m", "operator", "prod"),
	ginkgo.Entry("HOME env points git at another config", "HOME=/tmp/x git -C /srv/nuke-prod status", "operator", "prod"),
	ginkgo.Entry("XDG_CONFIG_HOME env points git at another config",
		"XDG_CONFIG_HOME=/tmp/x git -C /srv/nuke-prod status", "operator", "prod"),
	ginkgo.Entry("exported GIT_* variable in an earlier segment",
		"export GIT_CONFIG_PARAMETERS='core.fsmonitor=x'; git -C /srv/nuke-prod status", "operator", "unverifiable"),
	ginkgo.Entry("env -C prod chdir wrapper", "env -C prod git status", "operator", "prod"),
	ginkgo.Entry("helm -n prod get values", "helm -n prod get values RELEASE", "operator", "prod"),
	ginkgo.Entry("ssh -n prod get", "ssh -n prod get x", "operator", "prod"),
	ginkgo.Entry("timeout wrapper with kubectl namespace flag", "timeout 8 kubectlnukeprod -n prod get pods", "manager", ""),
	ginkgo.Entry("timeout wrapper with kubectl namespace flag and delete",
		"timeout 8 kubectlnukeprod -n prod delete pod x", "operator", "prod"),
	ginkgo.Entry("loop-bound raw command with unquoted expansion",
		"for c in \"kubectlnukeprod -n monitoring get --raw /api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$Q\"; do $c; done",
		"operator", "unverifiable"),
	ginkgo.Entry("loop-bound export of GIT_*", "for c in \"export GIT_CONFIG_PARAMETERS=x\"; do $c; done", "operator", "unverifiable"),
	ginkgo.Entry("git log --unified=0 prints patches", "git -C /srv/nuke-prod log --unified=0", "operator", "prod"),
	ginkgo.Entry("git log --binary prints patches", "git -C /srv/nuke-prod log --binary", "operator", "prod"),
	ginkgo.Entry("git branch --omit-empty creates a branch", "git -C /srv/nuke-prod branch --omit-empty foo", "operator", "prod"),
	ginkgo.Entry("git branch --sort creates a branch", "git -C /srv/nuke-prod branch --sort=-creatordate foo", "operator", "prod"),
	ginkgo.Entry("describe cm.v1 dumps ConfigMap data", "kubectlnukeprod -n prod describe cm.v1 app", "operator", "prod"),
	ginkgo.Entry("set -a exports a later GIT_* assignment",
		"set -a; GIT_CONFIG_PARAMETERS=x git -C /srv/nuke-prod status", "operator", "unverifiable"),
	ginkgo.Entry("set -o allexport exports later assignments", "set -o allexport; git -C /srv/nuke-prod status", "operator", "unverifiable"),
	ginkgo.Entry("oc -n prod delete with a kubectl-named option value",
		"oc -n prod delete pod x --kubeconfig=/tmp/kubectl", "operator", "prod"),
	ginkgo.Entry("helm -n prod with a kubectl-named option value",
		"helm -n prod get values RELEASE --kubeconfig=/tmp/kubectl", "operator", "prod"),
	ginkgo.Entry("helm -n prod with a kubectl-named operand",
		"helm -n prod get values /tmp/kubectl", "operator", "prod"),
	ginkgo.Entry("expansion-named export",
		"X=HOME=/tmp/x; export $X; git -C /srv/nuke-prod status", "operator", "unverifiable"),
	ginkgo.Entry("set -ea combined allexport flag", "set -ea; git -C /srv/nuke-prod status", "operator", "unverifiable"),
	ginkgo.Entry("shopt -o -s allexport", "shopt -o -s allexport; git -C /srv/nuke-prod status", "operator", "unverifiable"),
	ginkgo.Entry("loop body with unquoted --raw expansion",
		"for c in kubectlnukeprod; do $c -n monitoring get --raw /api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$Q; done",
		"operator", "unverifiable"),
	ginkgo.Entry("loop body with quoted --raw expansion",
		"for c in kubectlnukeprod; do $c -n monitoring get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$Q\"; done",
		"manager", ""),
	ginkgo.Entry("KUBECONFIG env override", "KUBECONFIG=/tmp/x kubectlnukeprod -n agent get pods", "operator", "prod"),
	ginkgo.Entry("HTTPS_PROXY env override", "HTTPS_PROXY=http://x kubectlnukeprod -n agent get pods", "operator", "prod"),
	ginkgo.Entry("PAGER env override", "PAGER=/tmp/x git -C /srv/nuke-prod log --oneline -1", "operator", "prod"),
	ginkgo.Entry("LESSOPEN env override", "LESSOPEN=|/tmp/x git -C /srv/nuke-prod status", "operator", "prod"),
	ginkgo.Entry("shell running a kubectl wrapper with -n prod", "bash kubectlnukedev -n prod delete pod x", "operator", "prod"),
	ginkgo.Entry("sh running an unknown kubectl wrapper", "sh kubectlfoo -n prod get pods", "operator", "prod"),
	ginkgo.Entry("logs -f is follow", "kubectlnukeprod -n prod logs -f deploy/x", "manager", ""),
	ginkgo.Entry("logs -f followed by a server flag", "kubectlnukeprod -n prod logs -f --server https://evil deploy/x", "operator", "prod"),
	ginkgo.Entry("get -f manifest", "kubectlnukeprod -n prod get -f secret.yaml", "operator", "prod"),
	ginkgo.Entry("get --filename manifest", "kubectlnukeprod -n prod get --filename app.yaml", "operator", "prod"),
	ginkgo.Entry("clobber redirect to a glob", "git -C /srv/nuke-prod status >| /srv/nuke-*/out", "operator", "prod"),
	ginkgo.Entry("clobber redirect into the prod checkout", "git -C /srv/nuke-prod status >|/srv/nuke-prod/x", "operator", "prod"),
	ginkgo.Entry("export PATH changes program resolution", "export PATH=$PATH:/x; git -C /srv/nuke-prod status", "operator", "unverifiable"),
	ginkgo.Entry("double-quoted $@ after --raw word-splits",
		"kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=$@\"",
		"operator", "unverifiable"),
	ginkgo.Entry("double-quoted ${a[@]} after --raw word-splits",
		"kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=${a[@]}\"",
		"operator", "unverifiable"),
	ginkgo.Entry("escaped \\>| still splits the pipe", "echo x \\>|git push --force origin x", "operator", "force-push/ref-delete"),
	ginkgo.Entry("LD_PRELOAD env prefix", "LD_PRELOAD=/tmp/x.so kubectlnukeprod -n agent get pods", "operator", "prod"),
	ginkgo.Entry("any env prefix refuses the read-only prod path", "FOO=bar kubectlnukeprod -n agent get pods", "operator", "prod"),
	ginkgo.Entry("BASH_ENV env prefix on git", "BASH_ENV=/tmp/x git -C /srv/nuke-prod status", "operator", "prod"),
	ginkgo.Entry("parallel wrapper appends stdin args", "parallel kubectlnukeprod -n prod get pods", "operator", "prod"),
	ginkgo.Entry("xargs wrapper appends stdin args", "xargs kubectlnukeprod -n prod get pods", "operator", "prod"),
	ginkgo.Entry("find -exec {} appends matched paths",
		"find . -name x -exec kubectlnukeprod -n prod get pods {} \\;", "operator", "prod"),
	ginkgo.Entry("clobber redirect split by a line continuation",
		"git -C /srv/nuke-prod status >\\\n|~/.claude/settings.json", "operator", "permission-grant"),
	ginkgo.Entry("wrapped xargs appends runtime args", "stdbuf -oL xargs kubectlnukeprod -n agent get pods", "operator", "prod"),
	ginkgo.Entry("double-quoted ${@} after --raw word-splits",
		"kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=${@}\"",
		"operator", "unverifiable"),
	ginkgo.Entry("double-quoted ${@:1} after --raw word-splits",
		"kubectlnukeprod -n monitoring get --raw \"/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/api/v1/query?query=${@:1}\"",
		"operator", "unverifiable"),
	ginkgo.Entry("git log --check prints diff content", "git -C /srv/nuke-prod log --check", "operator", "prod"),
	ginkgo.Entry("echo with $@ is not a raw command", "echo \"$@\"", "manager", ""),
	ginkgo.Entry("--raw attached to a Prometheus query path",
		"kubectlnukeprod -n monitoring get --raw=/api/v1/namespaces/monitoring/pods/prometheus-0:9090/proxy/api/v1/query?query=up",
		"manager", ""),
	ginkgo.Entry("keyword-prefixed wrapper delete", "then ionice kubectlnukeprod -n prod delete pod x", "operator", "prod"),
	ginkgo.Entry("keyword-prefixed double wrapper delete",
		"for i in 1; do env time kubectlnukeprod -n prod delete pod x; done", "operator", "prod"),
	ginkgo.Entry("brace-prefixed watch wrapper delete", "{ watch kubectlnukeprod -n prod delete pod x; }", "operator", "prod"),
	ginkgo.Entry("if-then wrapper delete", "if true; then ionice kubectlnukeprod -n prod delete pod x; fi", "operator", "prod"),
	ginkgo.Entry("negated wrapper delete", "! setsid kubectlnukeprod -n prod delete pod x", "operator", "prod"),
	ginkgo.Entry("keyword-prefixed wrapper on kubectlprod", "then ionice kubectlprod -n prod delete pod x", "operator", "prod"),
	ginkgo.Entry("fi-prefixed wrapper delete", "fi ionice kubectlnukeprod -n prod delete pod x", "operator", "prod"),
	ginkgo.Entry("keyword-prefixed wrapper read-only stays manager",
		"then ionice kubectlnukeprod -n prod get pods", "manager", ""),
	ginkgo.Entry("loop wrapper read-only stays manager",
		"for i in 1; do watch kubectlnukeprod -n prod get pods; done", "manager", ""),
	ginkgo.Entry("wrapped read-only prod command stays manager",
		"ionice kubectlnukeprod -n prod get pods", "manager", ""),
	ginkgo.Entry("git status -v prints the diff", "git -C /srv/nuke-prod status -v", "operator", "prod"),
	ginkgo.Entry("git status --verbose prints the diff", "git -C /srv/nuke-prod status --verbose", "operator", "prod"),
	ginkgo.Entry("git status -sv cluster prints the diff", "git -C /srv/nuke-prod status -sv", "operator", "prod"),
	ginkgo.Entry("git status -uall stays manager", "git -C /srv/nuke-prod status -uall", "manager", ""),
	ginkgo.Entry("git status --porcelain=v1 stays manager",
		"git -C /srv/nuke-prod status --porcelain=v1", "manager", ""),
)
