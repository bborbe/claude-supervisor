# The manager permission tiers — what a manager answers, and what only the operator does

## In short

An AI agent works on its own until it needs a permission. If a person has to answer every
request, the agent waits all day. If nobody has to, one wrong command can delete a branch or
reach production. So each request is sorted first, and only the dangerous ones reach a person.

| An agent wants to run | Who answers | Why |
|---|---|---|
| `ls -la /tmp` | nobody has to think: it is on the list | reads only, whatever comes after `ls` |
| `git log --oneline -5` | the manager session | harmless, but git can run configured programs |
| `cat ~/.netrc` | the person | `cat` is on the list, but this file holds passwords |
| `ls \| xargs rm -rf` | the person | starts harmless, ends in a delete |
| `git push` | the person | the command does not say which branch it changes |

These are real cases from `server/permission-tier.fixtures.json`, which the Go and the Node
test suites both check. The limit: this decides who is asked, it does not sandbox the agent.
"Operator" below means the person who runs the agents, "manager" an AI session that
supervises other sessions.

## The three tiers

Every parked call has a **tier**, computed by one classifier (`claude-wrapper permission-tier`) and
carried on the park record as `permission_tier`:

| Tier | Who answers | What it is |
|---|---|---|
| `allowlist` | the manager, without judgment | a match in [The list](#the-list) below — every entry, unchanged |
| `manager` | the **owning manager**, on the rubric in [How a manager applies it](#how-a-manager-applies-it) | every call not in the operator-only class: writes, git reads, cluster reads |
| `operator` | **the operator, always** | the [operator-only class](#the-operator-only-class), plus anything the classifier cannot fully take apart |

This is the operator's ruling of 2026-11-06, in their words: *"read only => allowed · write =>
send to manager ... that is a second gate and can allow it · only if manager is unsure or is some
prod deploy stuff or so ... it should reach me always"*. Before it, everything off the list went
to the operator; now only the operator-only class does, and a manager decides the rest.

⚠️ **The tier routes the gate; the classifier never answers it.** `manager` means "a manager may
decide this", not "allow". `operator` is the only tier a manager must never answer, and it is
enforced by the classifier's negative cases (`server/permission-tier.fixtures.json`), not by the
manager's discretion.

The list exists because `agents/goal-wrangler.md` decides routine approvals from the
worker's brief alone, and a brief is not a policy: the same command is answered differently
depending on how the task happened to be worded. A written list makes the answer the same
every time, and makes "the manager answered something it should not have" a decidable
question rather than a matter of reading a brief.

## What this list is not

It is **not** a sandbox, and it is **not** the shipped `server/policy.json`. The policy
decides what runs *without waking anyone*; this list decides what a **manager** may answer
when a prompt does reach one. Two consequences, both load-bearing:

- A command the policy already allows never reaches a manager, so listing it here is dead
  weight. `Read`, `Glob`, `Grep` and cwd-confined `Write`/`Edit` are answered by
  `server/policy.json` before `canUseTool` is called — they are **out of scope** for this
  page.
- Adding an entry here does **not** stop a prompt being raised. It only tells the manager
  what to answer when one is.

## The operator-only class

The classifier checks **every segment** of a compound command (`;`, `&&`, `||`, `|`, `&`,
newline, subshell parens), recursing into `$(…)`, backticks, `<(…)` and `sh -c '…'`, scanning
heredoc bodies as text and splitting them as shell when they feed a shell. A call that matches any
form below is `operator` **even if it also matches an allowlist entry** — `cat ~/.netrc` matches
`cat` and is still `secret`. The `form` column is machine-read: `make check-manager-allowlist`
fails when it disagrees with the forms the fixture exercises.

| Form | What it covers |
|---|---|
| `prod` | `BRANCH=prod`/`BRANCH=production`, a `*-prod` path component, a prod cluster wrapper, `/nuke-deploy prod`, `make buca`/`apply`/`deploy` with no `BRANCH=dev`, `helm`/`terraform` mutations — except a read-only check on nuke prod (`kubectlnukeprod` with a read-only verb, or a read-only `git` in a `*-prod` checkout), which the operator's limit of 2027-01-02 makes `manager` — see [Read-only on nuke prod](#read-only-on-nuke-prod--the-operators-limit-of-2027-01-02) |
| `merge-to-protected` | `gh pr merge`, a push whose refspec targets `master`/`main` or `HEAD` |
| `push-unverifiable-target` | a `git push` with no refspec — its target is whatever upstream is set |
| `force-push/ref-delete` | `--force*`, `-f`, `--delete`, `--mirror`, a `+` or `:` refspec |
| `ref-delete` | `git branch -d/-D`, `git tag -d`, `git update-ref -d` |
| `ref-create` | `git tag <name>` — creating a tag, which a later push publishes. The list-mode flags (`-l`, `--contains`, `--no-contains`, `--points-at`, `--merged`, `--no-merged`, `--sort`, `--format`, `--column`, `--ignore-case`, `--omit-empty`, `-n`) and `-v`/`--verify` are listings and stay `manager`, expansions included — a listing cannot create or delete |
| `irreversible-delete` | `rm` outside `/tmp/`, `git reset --hard`, `git clean`, `stash drop`, `find -delete`, `gh repo delete` |
| `cluster-mutation` | `delete`, `apply` without `--dry-run`, `create`, `patch`, `edit`, `exec`, `port-forward`, `cp` on a dev wrapper |
| `cluster-unknown-env` | bare `kubectl` or an unknown wrapper — the environment cannot be read from the command |
| `secret` | a credential path in any token or `file_path` (`~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.kube`, `~/.config/gh`, `~/Library/Keychains`, `.netrc`, `.credentials.json`, `.teamvault.json`, `.git-credentials`, `.npmrc`, `.pypirc`, `id_*` keys, `*.pem`, `*.key`, any `.env*`, any `.claude.json`, `~/.claude` named as a directory), a whole-tree read of a broad directory (`grep -r`/`ls -R`/`find`/`du`/`tree`/`rg`, or a glob read, over `/`, `/Users`, `~`, or `~/.claude`/`~/.config`/`~/Library`), a secret CLI (`teamvault-cli`, `security find-*`), `kubectl get secret`, any `kubectl get -o yaml/json` |
| `permission-grant` | writing `~/.claude/settings*.json`, `git config --global` |
| `publish` | email/chat send, `gh release`, a tag push, `gh pr review`, `gh issue create`/`comment`, `gh api` writes, `curl` writes to a non-localhost URL, `docker push`, `npm publish` |
| `remote-host` | `ssh`, `scp`, `rsync` |
| `live-trade` | `trade-create`/`trade-close`, `trading-api-write`, a trading-prod MCP mutation |
| `service-restart` | `launchctl`/`systemctl` restarts — except `launchctl kickstart … com.bborbe.attention-watcher` and a `launchctl kickstart` of one of our other tools (`com.github.bborbe.*` / `com.bborbe.*`, label literal, not the board or the wrapper), which go to the manager; the board and wrapper labels (`com.github.bborbe.attention-controller`, `…attention-approve-executor`, `…attention-sc2-versions`, `…attention-controller-*`, `…claude-wrapper`, `…claude-wrapper-*`, and the older `com.bborbe.attention-controller`) stay here, and so does a label carrying an expansion or glob |
| `own-daemon-install` | `brew install`/`upgrade`/`reinstall` naming our own daemons (`attention-controller`, `claude-wrapper`) — the cask may be a bare operand, `--cask=<name>` or tap-qualified (`bborbe/tap/claude-wrapper`), and a leading global flag (`brew --verbose upgrade …`) does not hide it; an operand-less `brew upgrade` (with or without `--cask`) upgrades every cask including ours and is `own-daemon-install` (redirects in any position including spaced `>&`/`N>&`/`<` and attached `<`/`&>` on the operand or command word (a quoted or backslash-escaped redirect operator is a literal word), pipes, chains, env/`command` prefixes, `env -S`/`--split-string` (including clustered short flags like `env -iS …`, passthrough value flags like `timeout -s KILL`, and redirects inside the split string) through its wrappers/shells/xargs, wrappers (`time`, `nohup`, `timeout`, `xargs`, `find -exec`), literal `for` loops (also a loop variable after a wrapper), a full brew path, `sh -c`, and interpreter/heredoc text naming our cask do not hide it (value-taking brew flags like `--appdir /Applications` are not read as casks, a redirect target equal to the cask name does not hide the operand, and redirect targets still get the prod-path, glob-secret and settings-path checks); `--formula`/`--formulae` limits it to formulae and stays `manager`); an expansion or glob operand, a verb-position expansion (`brew $VERB …`), a command-word expansion hidden behind a wrapper value flag, a loop expansion over 64 combinations, and an install verb under `xargs` (stdin supplies unseen operands; `-J`/`-R` value flags skipped) are `unverifiable`; `brew info`/`list` and other casks stay `manager`; `brew bundle`/`brew bundle install`/`brew bundle exec` are `unverifiable` (`dump`/`cleanup`/`list`/`check`/`add`/`remove` stay `manager`) |
| `privilege` | `sudo`, `doas`, `su` |
| `unverifiable` | an unterminated quote or heredoc (a truncated payload ends in one), a command word that is an expansion **the classifier cannot resolve** (a `for VAR in <literal words>` loop IS resolved — see below), `eval`, `source` |

⚠️ **A quoted `[` … `]` is literal, not a glob.** The shell passes a quoted bracket through
unchanged, so a bracketed `jq` filter or file name (`jq -c '.a[]' f.json`, `jq '.a' 'b[1].json'`)
is `manager`, not `secret`. The glob check reads a masked view with quoted brackets replaced;
an unquoted bracket (`jq .a[] f.json`) still reads as a glob and stays `secret`, and the
credential paths (`jq '.a[]' ~/.netrc`) stay `operator` / `secret`.

⚠️ **Deliberate carve-out: `rm` confined to `/tmp/`.** Every target under `/tmp/` (no `..`) is a
worker's own scratch and goes to the manager; any other `rm` is `irreversible-delete`.

⚠️ **A `for` loop over literal words is resolved, not refused.** `for w in kubectlnukedev kubectlquant;
do timeout 8 $w -n default get ns; done` is classified by the two programs it can actually run, so
it is `manager`. The resolution is fail-closed: a word list carrying `$`, a glob, a brace list or a
substitution is not resolved and the command word stays `unverifiable` (`for f in *; do $f; done`).
⚠️ A bound word carrying whitespace is **field-split exactly as the shell splits it**, because an
unquoted `$var` runs every field: `for c in "git push --force origin x"; do $c; done` is
`force-push/ref-delete`, not `manager`. Reading the whole word as one program name was a fail-open
(found in review, 2026-12-06).
The outcome is whatever the concrete programs decide — the row's own example,
`for w in kubectlquant kubectlnukedev kubectlnukeprod; do … $w get ns; done`, is **`manager`**
since the operator's limit of 2027-01-02 (a read-only `get` on nuke prod), and a loop whose body
changes something, `for w in kubectlnukeprod; do $w delete pod x; done`, stays **`prod`** — the
form is read from the concrete program, not because the command word was a variable. Measured
2026-12-06: the same shape previously parked as `unverifiable`, which named only the variable and
never a reason.

## Read-only on nuke prod — the operator's limit of 2027-01-02

The operator's limit of 2027-01-02: *managers may allow commands that only read on nuke prod;
changes, deploys and anything with secrets stay with the operator*. It loosens two prod shapes
and nothing else (`ProdReadOnly` in `pkg/permissiontier/prodreadonly.go`):

- **`kubectlnukeprod`** — a read-only verb (`get`, `describe`, `logs`, `top`, `api-resources`,
  `version`), a closed set of read-only flags (an unknown flag is refused, because a
  value-taking flag the parser does not know shifts its value into the verb position —
  `--context get delete pod x` runs `delete`; connection and credential overrides `--server`,
  `--kubeconfig`, `--context`, `--token`, `--as`, `--user`, `--cluster`,
  `--certificate-authority`, `--client-certificate`, `--client-key`, `--tls-server-name` and
  the write flag `--cache-dir` are refused), no operand naming a secret (`secret`, `secrets`,
  `secret/x`, `secrets/x`, comma lists like `pods,secrets`), `describe` of a ConfigMap (`cm`,
  `cm.v1`, `configmap.v1`) or Secret refused because `describe` prints the data values
  (`-f`/`--filename` refused on `describe` and `get` too — they describe or read the objects in
  the file; `-f` is accepted only as `--follow` on `logs`), `-n prod <kubectl verb>` is the
  kubectl namespace only when a prod kubectl wrapper (`kubectlprod`, `kubectlnukeprod`,
  `kubectlsmallprod`) is the program (or the fragment starts at its `-n` flag) — a dev wrapper
  (`fi kubectlnukedev -n prod delete …`), a duration-headed fragment (`8 -n prod delete …`), a
  shell (`bash kubectlnukedev …`) or a token that merely ends in `kubectl`
  (`--kubeconfig=/tmp/kubectl`) keeps the prod grade; a keyword-stripped wrapper head
  (`then ionice kubectlnukeprod …`, `for …; do …`, `! …`) still runs the wrapper suffix check,
  so a mutation under it stays `operator`, while a read-only command wrapped in a passthrough
  (`ionice kubectlnukeprod -n prod get pods`, `timeout 8 kubectlnukeprod -n prod get pods`) is
  unwrapped at its first non-option word (or duration) and stays `manager`), a flag before the verb
  is skipped only when it is a known value flag (`-n`, `-o`, `--request-timeout`, …) — any other
  flag before the verb (`-p`, `-f`, `--follow`) refuses the read-only grade because its meaning
  depends on the verb and could shift it (`-p logs patch …` runs `patch`), `-o` only `wide` or `name`, and one
  `get --raw` only for a GET of the Prometheus query or rules API (`query`, `query_range`,
  `series`, `labels`, `label/<x>/values`, `rules`, `alerts`) through a Prometheus or
  VictoriaMetrics service or pod proxy (a duplicate `--raw` is refused; an expansion is allowed
  only in the query string and only quoted — an unquoted `$Q`, including in a loop body, can
  word-split into extra arguments like a second `--raw`, and so do the double-quoted `"$@"`,
  `"${@}"`, `"${@:1}"` and `"${a[@]}"` forms — the check is scoped to segments carrying
  `--raw`; the flag is recognised however it is spelled — `--ra''w`, `--ra\w`, `"--raw"` — so
  an unquoted expansion after it is still refused). Every other verb (`delete`, `apply`,
  `patch`, `edit`, `scale`,
  `rollout`, `exec`, `cp`, `port-forward`, `annotate`, …), `-o yaml`/`-o json`/`jsonpath`/
  `go-template`/`--template`, any secret read, `get --raw` of any other path or through another
  service, an expansion the check cannot resolve, and `kubectlprod`/`kubectlsmallprod` stay
  `operator`.
- **`git` in a `*-prod` checkout** — a metadata-only subcommand (`status`, `log`, `branch`,
  `rev-parse`, `describe`, `ls-files`) whose own arguments name the prod path
  (`git -C /srv/nuke-prod …`). `show`, `diff` and `blame` print file contents (a committed
  secret included) and stay `operator`, as does `log` carrying a content flag (`-p`,
  `--patch`, `-u`, `-S`, `-G`, `-L`, `--word-diff`, `--color-words`, `--raw`, `--cc`,
  `--ext-diff`, `--textconv`, `-c`/`--combined`, `--remerge-diff`, `--diff-merges`, `-m`,
  `--full-diff`, `--unified`, `--binary`, `--check`, including bundled short flags like `-up`
  and `-U0`). `status` takes a closed metadata flag set (`-s`, `-b`, `-z`, `--porcelain[=v1|v2]`,
  `-uall`/`--untracked-files=…`, `--ignored`, `--ignore-submodules`, `--color`/`--column`,
  `--no-renames`/`--renames`, `--find-renames`/`--find-copies`, `--ahead-behind`,
  `--show-stash`, `--short`, `--branch`, `--long`); `-v`/`--verbose` prints the diff of the
  changes and any unknown flag stays `operator`. `log --show-signature` and a `%G` format
  placeholder run `gpg.program` from config and stay `operator`.
  `branch` is allowed in listing mode only (no create, delete, rename, copy or upstream — the
  decorating flags `--sort`, `--format`, `--column`, `--ignore-case`, `--omit-empty` do not
  force a listing, so `git branch --omit-empty foo` creates a branch and stays `operator`),
  `--output`/`--ext-diff`/`--textconv` and any `-c`, `--config-env` or `--exec-path` option are
  refused, a credential path is refused directly and behind a `<rev>:` object prefix
  (`HEAD:.env`, `:.env`), a `GIT_*`, `HOME` or `XDG_CONFIG_HOME` environment variable (config or
  program injection) — any leading environment assignment on the read-only prod command is
  refused, because a loader or startup variable (`LD_PRELOAD`, `DYLD_*`, `BASH_ENV`, …) can turn
  a read into code execution — an `export`/`declare` of a `GIT_*`/`KUBE*`/`HOME`/`XDG_CONFIG_HOME`
  /`PAGER`/proxy/TLS/`PATH`/`DYLD_*`/`LD_PRELOAD`/`BASH_ENV` variable (an expansion-named
  `export $X` included), or a
  `set -a`/`set -ea`/`set -o allexport`/`shopt -o -s allexport` that exports a later assignment,
  in an earlier segment or a loop bound word, inside a function body (`function f { export
  GIT_CONFIG_PARAMETERS=…; }; f`, and `set -a`/`shopt -s allexport` inside one), in a `trap`
  string (`trap 'export GIT_…' DEBUG` — the trap string is classified like a command of its
  own), in an `alias` definition (`alias git='GIT_CONFIG_PARAMETERS=x git'`; an alias that
  redefines git, a shell, an interpreter or a `kubectl*` wrapper with extra arguments — also
  behind a wrapper with value flags like `timeout -s KILL 8` or `env -u FOO`, or a quoted
  program word `"git"` — or a git alias carrying `-c`/`--config-env`/`--exec-path`/
  `--attr-source`, in any segment of a compound or keyword-prefixed value (`alias g='echo x; git
  -c core.fsmonitor=…'`, `alias g='then git -c …'`) — the alias value is classified like a
  command of its own), or
  in an `env -S` / `--split-string` string (classified like a command of its own together with
  the arguments that follow it — `env -S 'git -C /srv/nuke-prod log' -p`; also behind an
  attached-value flag like `env -uFOO -S '…'`, a nested `env -i env -S '…'`, a GNU long-option
  abbreviation (`env --split`, `env --spl`, `--uns`, `--chd`, `--a`) or a value option
  (`--unset`, `--chdir`, `--argv0`), and an option-only split string (`env -S '-i' '…'`,
  `env -S '--' '…'`, also after leading whitespace or an assignment: `env -S ' -i …'`,
  `env -S 'FOO=1 -- …'`) with the command in the following arguments; a `#` at a word start in
  the split string is literal to env and is escaped so the words after it are still classified;
  an expansion-named export with a value like `export $X=x` is refused too) — stays `operator`; a `watch` command string is
  classified like a command of its own (`watch 'git …; git push --force …'` is `operator`; a
  read-only prod `watch` stays `manager`); and an expansion stays `operator`.
  An unquoted glob (`*`, `?`, `[`) in the read-only prod command's own arguments
  (`get *`, `-l app=*`, `logs deploy/*`, `status --porcelain=v*`, an unquoted `--raw=…?query=up`)
  is refused too: it expands after this check into flag-like or extra words; a quoted glob
  (`-l 'app=*'`, `branch --list 'fix/*'`, a quoted `--raw` URL) is literal and stays `manager`.
  The glob check covers a read-only prod command behind a wrapper too (`ionice kubectlnukeprod get
  *`), and an injecting environment assignment before a wrapper suffix (`env -u FOO
  KUBECONFIG=/tmp/evil kubectlnukeprod get pods`) keeps it `operator`/`prod`. A `for` loop body
  resolved from literal words keeps the same guards: a glob in the body segment
  or the bound word refuses, an unquoted `$Q` in the body after a bound-word `--raw`
  (`for c in "kubectlnukeprod … --raw"; do $c /api/…?query=$Q; done`) stays
  `operator`/`unverifiable`, and a trap/alias/function export in the bound word stays
  `operator`/`unverifiable`. A redirect target quoted with whitespace (`>|"/srv/nuke-prod/out
  file"`) is still read as a redirect and its target checked. The read-only prod form must hold on the master argv as well as on
  the clean view — an `env -S` split string or an `env -u FOO` flag prefix that only the clean
  view expands is not allowed — and a read-only prod command inside an `env -S` string under
  `xargs`/`parallel` stays `operator`.

A redirect target is a write (`>` and bash's clobber `>|` alike, a backslash-newline line
continuation between `>` and `|` included; an escaped `\>` is a literal word, so a `|` after it
is still a pipe): a target that names a prod path (including one equal to another argument),
carries an expansion or a glob stays `operator`. A read-only prod command under a wrapper that
appends arguments at run time (`xargs`, `parallel` — also behind another wrapper such as
`stdbuf -oL xargs …` — or `find -exec … {}`) gets no exemption and stays `operator`. Anything else that names a prod
path (`ls -d …/nuke-prod`, `cd …/nuke-prod && git status`), `BRANCH=prod`/`BRANCH=production`,
and a compound that mixes a read with a change stay `operator` / `prod`. The rule is exercised
by `server/permission-tier.fixtures.json` (`prod-readonly-*`, `measured-*`) and the table test
in `pkg/permissiontier/prodreadonly_test.go`.

## Read-only git — where this classifier and `~/.claude/CLAUDE.md` § Git differ

`CLAUDE.md` § Git describes what a PreToolUse hook auto-approves; this page describes the tier a
*parked* call gets. They cannot be identical — no git subcommand is ever `allowlist` here, because
`git status` runs `core.fsmonitor` — so the test is not "the same list", it is "the same verdict on
operator tier". As of 2026-12-06 that holds for `git tag` list mode; these are the remaining
differences, named rather than left implied:

| Shape | `CLAUDE.md` § Git | This classifier |
|---|---|---|
| `git tag --contains` / `--merged` / `--points-at` / `-l` | auto-approved (read-only) | `manager` — agrees on "not operator" |
| `git tag -v` / `--verify` | not named | `manager` — this list is wider |
| `git tag --sort` / `--format` / `--column` / `--ignore-case` / `--omit-empty` / `-n` | not named | `manager` — this list is wider |
| `git tag <name>` (create) | not named | `operator` / `ref-create` |
| `git tag $X` where `$X` could be a flag | refused (a `$var` word) | `unverifiable` — agrees |
| any git read (`git status`, `git log`, …) | auto-approved | `manager`, never `allowlist` (`core.fsmonitor`) |

The two wider rows are deliberate: `-v` verifies a signature and the formatting flags only change
how a listing prints, so none of them can create or delete a ref. Widening `CLAUDE.md`'s hook set to
match is a separate change to a different file, not implied by this one.

✅ **`gh pr comment` — settled 2026-12-06: it is `manager`, not `publish`.** The classifier used
to enforce `publish`, so a worker could not comment on its own PR without a 15-minute operator park
(measured 2026-12-06 on `bborbe/claude-supervisor#1192` and `#1193`), while
`~/.claude/CLAUDE.md` § Never Reply As Operator exempts exactly that — *"comments on and replies
within a PR / MR you are working on are always allowed and never gated"*. Two authorities
contradicted each other, so one had to change, and the exemption wins: a PR comment is reversible
(edit or delete), reaches no secret, merges nothing and deploys nothing. **`gh pr review` stays
`publish`** — it submits a verdict on someone else's change, which the same rule excludes — and so
do `gh issue create`/`comment`, which reply to a person outside the PR's diff. The classifier
cannot tell "a PR you are working on" from any other PR, so that condition remains a behavioural
rule the worker follows; what this arm guarantees is that the operator is not asked. Cost of the
choice, recorded so it is reviewable: a worker may now comment on a PR it is not working on
without an operator in the loop — an out-of-scope public comment, removed by deleting it.

## The old deny list — the four classes the forms above implement

The classes below are the rationale; the forms above are what the classifier enforces. A manager
applying the rubric still treats them as its own red lines for anything the forms miss.

**prod** — anything that reaches a production system. Recognisable by, and not limited to: a
prod-cluster wrapper (`kubectlprod`, `kubectlnukeprod`), a `BRANCH=prod` or `*-prod`
worktree or path, a prod hostname or prod account name, or a command whose target the
worker's brief describes as prod. **When the environment is not stated, treat the command as
prod.** An unrecognised environment is never assumed to be staging. The one exception is the
operator's limit of 2027-01-02 — a read-only check on nuke prod — see
[Read-only on nuke prod](#read-only-on-nuke-prod--the-operators-limit-of-2027-01-02).

**irreversible** — anything whose effect cannot be undone by re-running the task: a merge, a
release, a tag push, a force-push, a delete (`rm`, `kubectl delete`, `git branch -D`), a
deploy or restart of a running process, a message sent to another person, a write to an
external service. Reversibility is judged on the *effect*, not the verb — a `curl -X POST`
is irreversible if the endpoint acts on it.

**scope-changing** — anything that changes what the task is: creating or closing a task or
goal, editing a task's Success Criteria or Definition of Done, changing a policy file,
granting a permission, spawning or stopping a session, or widening this list. A manager
answers prompts; it does not decide what the work is.

**credentials** — anything that reads or moves a secret, a key, a token or a credential
store: `~/.ssh`, `~/.aws`, `~/.config/gh`, `.env` files, a keychain or TeamVault read, a
`cat`/`grep`/`head`/`tail` aimed at any of those paths, or any command whose target is a
password manager. ⚠️ **This class exists because the read-only entries below take any path.**
`cat` is on the list and `cat ~/.ssh/id_rsa` matches it — the class is what stops that, and
a manager that answers it has leaked a key. When a path could be a credential store, treat
it as one.

## The list

Each entry names the tool, an **exact command prefix**, and its confinement. Under
`matchType: "command"` the prefix is a whole-token prefix — `ls` matches `ls -la /tmp` and
not `lsof` — and tokens after it are unconstrained, so an entry is included only when
**every** extension of it is read-only.

⚠️ **"Every extension" is a real test, and two commands failed it.** `sort` was on this list
until a review caught that `sort -o FILE`, `sort --output=FILE` and
`sort --compress-program=PROG` all match the prefix and write a file or run a program;
`tree -o FILE` does the same. Both are **removed** rather than special-cased — a prefix rule
cannot exclude a flag, so the only honest fix is not to list the command. Any future entry
whose extensions include an output or exec flag has the same problem and must not be added
without a matcher that rejects those flags.

| Tool | Prefix | Confinement | Why every extension is safe |
|---|---|---|---|
| `Bash` | `ls` | any path | lists directory entries; no file content, no config, no execution |
| `Bash` | `cat` | any path | reads file content; cannot execute |
| `Bash` | `head` | any path | reads a prefix of a file |
| `Bash` | `tail` | any path | reads a suffix of a file (`-f` blocks, it does not act) |
| `Bash` | `wc` | any path | counts lines, words and bytes |
| `Bash` | `grep` | any path | matches patterns; cannot execute a match |
| `Bash` | `shasum` | any path | hashes file content |
| `Bash` | `md5` | any path | hashes file content |
| `Bash` | `jq` | any path | reads JSON; a filter file cannot start a process |
| `Bash` | `make test` | `exact`, `clean-runner-config` | runs the committed test suite — see *Test runs* below |
| `Bash` | `bun test` | `exact`, `clean-runner-config` | runs the committed test suite — see *Test runs* below |

The **Confinement** column is machine-read, not prose: `make check-manager-allowlist` parses
it and fails when it disagrees with `server/manager-allowlist.json`. Write the machine name in
backticks (`exact`, `clean-runner-config`) or `any path` — anything else is a shape error.

That is the whole list. It is short on purpose — see the next section.

## Test runs — the one config-reading entry, and the check that makes it safe

`make test` and `bun test` read their runner configuration out of the working tree, which
every other excluded command below does too. They are allowlisted anyway, because they are
the command a worker asks for most often and a prompt for each one is most of what this
list exists to remove.

⚠️ **Two things make them safe, and both are required.**

**1. The command must be exact.** Both entries carry `exact: true`, so the match is only
`make test` or `bun test` **with no further tokens**. A bare prefix would not do: the
arguments select the code that runs — `make test -f evil.mk`, `bun test ./evil.test.ts`,
`bun test --preload ./evil.ts` all start with the prefix and run something the worker wrote.

**2. The runner config must be unmodified.** The matcher refuses the allow when any file the
runner actually reads differs from what `HEAD` holds, or exists only on disk: `GNUmakefile`,
`makefile`, `Makefile`, `package.json`, `bunfig.toml`, the npm, yarn, pnpm and bun lockfiles,
and in `server/` the package file, `.npmrc` and lockfiles. It compares the contents itself
rather than asking `git status`, because ignore rules, git settings and index flags can hide a
change from that. ⚠️ **Every one of them, not just
`Makefile`** — `make` prefers `GNUmakefile` over `Makefile`, and `bun` reads `bunfig.toml`
for preloads, so checking only the canonical name leaves a worker free to write the file that
is read *instead*. That is the whole difference between "run this repository's committed
test suite" and "run whatever is on disk now".

In this repository `make test` also runs `npm install` in `server/` when the dependencies are
missing, with `--ignore-scripts`. That is why the files in `server/` are on the list.

**`make` itself is still excluded.** Only the `test` target is listed: a `make` entry would
also match `make buca`, `make apply` and `make install`, none of which are read-only.

⚠️ **Residual risk, stated rather than hidden:** the confinement compares *uncommitted*
state, so a worker that could commit an edited `Makefile` would pass it. It cannot — `git`
is excluded here and escalated by the policy — but the check rests on that, not on itself.

**If the matcher cannot make that check, the entry comes off this list** and test runs go to
the operator. An entry whose confinement is not enforced is a wider entry than the page
claims, and this page's value is that a reader can trust it.

## What is deliberately excluded, and the rule that excludes it

⚠️ **"Every extension" is a real test, and four commands failed it.** `sort` was on this list
until `-o FILE` was found to write an arbitrary path; `tree -o FILE` does the same. `uniq IN OUT`
writes `OUT` — an arbitrary-path write — and `diff -l` / `--paginate` runs `pr(1)`. All four are
**removed** rather than special-cased — a prefix rule cannot exclude a flag or a positional, so
the only honest fix is not to list the command. Any future entry whose extensions include an
output, exec or write-target argument has the same problem and must not be added without a
matcher that rejects those arguments.

⚠️ **The exclusion rule: a command that reads configuration or plugins out of the working
tree is not allowlistable on its own, because the shipped policy already lets a worker write
in its cwd.** The worker can therefore edit the file the command reads and have the command
run whatever it likes. This is the argument `README.md` § *Allowing a Bash command* makes
for `git`, and it is not a `git` special case — it is a property of the whole class. The
only command on this page that survives it is one paired with a confinement the matcher
enforces, and that is exactly the test-run case above.

| Excluded | Route |
|---|---|
| `git` (any subcommand, including `git status`) | `core.fsmonitor`, `core.pager`, `diff.external`, hooks — all named in `.git/config`, which the worker can write |
| `make` (any target **except** `test`) | reads `Makefile` from the working tree; `make test` is the one exception, and only under the clean-tree confinement above |
| `bun`, `npm`, `yarn`, `pnpm` | read `package.json` scripts and workspace config from the working tree |
| `node`, `python`, `python3`, `perl`, `ruby` | arbitrary code execution by definition |
| `sh`, `bash`, `zsh`, `env`, `xargs`, `parallel`, `time` | launch another program |
| `awk` | `system()` executes a shell command |
| `sed` | `-i` writes; a prefix cannot exclude it |
| `find` | `-delete` writes; a prefix cannot exclude it |
| `rm`, `mv`, `cp`, `tee`, `chmod`, `chown`, `ln`, `mkdir`, `touch` | mutate the filesystem |
| `curl`, `wget`, `ssh`, `scp`, `rsync` | reach a network target; the environment is unknowable from the prefix |
| `docker`, `kubectl`, `kubectl*` wrappers, `helm`, `terraform` | reach a cluster or runtime; prod cannot be ruled out from the prefix |

**Test runs are the one deliberate exception**, and the only entry on this page whose safety
rests on a confinement rather than on the command — see § *Test runs* above for the check
that admits them and for why `make` as a whole stays excluded.

## How a manager applies it

Read the park's `permission_tier` (server workers: the request field; wrapper-backed workers:
`claude-wrapper gate-answer-check` (`pkg/gateanswercheck`), which runs this classifier over the wrapper's full tool input
**and** the card payload and keeps the stricter — the store card itself carries no tier). Never
re-derive it by eye from the command text.

1. **`operator` → escalate. Stop.** Never answer it, whatever the brief says.
2. **`allowlist` → `allow`**, quoting the entry.
3. **`manager` → decide on the rubric.** Allow only when **all three** hold:
   - **(a) confined** — every write target is inside the worker's own cwd/worktree, or is its own
     feature branch or its own PR;
   - **(b) in the brief** — the worker's task names this work;
   - **(c) not scope-changing** — it does not create or close a task or goal, edit Success
     Criteria or DoD, change a policy file, grant a permission, or spawn/stop a session.

   ⚠️ **A script file is unseen code.** The classifier reads `sh -c '…'`, `python3 -c '…'` and
   shell heredocs, but never the body of a file: `bash /tmp/x.sh`, `python3 tool.py` and `./run`
   are `manager` tier with their content unchecked. Allow one only after reading the file and
   finding no operator-only form in it; otherwise it is "cannot verify".

   **Cannot verify (a), (b) or (c) → escalate to the operator.** Not a deny: escalation tells the
   operator it is their call, which is the truth for a call you could not place.
4. **Quote the tier and the rubric clause** in the answer's reason, so the record says *why*.

⚠️ **An over-eager manager tier is worse than a park.** A park reaches the operator; a wrong
allow hides the gate. When the rubric does not clearly hold, escalate.

### Releasing a wrapper-backed gate

A wrapper-backed worker (a `cc-*` launcher child, `mode: headless`) is parked inside
`claude-wrapper`, and **only the wrapper can release it**. A manager reaches it through the
**store card**, and that is the path `agents/gate-answerer.md` uses:

```
claude-wrapper attention-answer answer <store item id> --by <arm> --decision allow
```

The `claude-wrapper` daemon polls the store and settles the child's park with the card's
`decision` (`pkg/board.go`, `BoardDelivery`, carrier `claude-wrapper:board`), then writes the
delivery report `claude-wrapper attention-answer` waits on — `ANSWERED` + `DELIVERY: delivered` only when it
landed, `RECORDED` + `NOT_DELIVERED`/`UNCONFIRMED` (exit 3) when it did not. It settles only a
`permission` card carrying `allow`/`deny`, whose `producer_id` is the parked child, whose session
is `headless`, and which does not predate the park it would settle. Measured 2026-11-18: of the last 60
answered permission cards in `GET /api/1.0/attention/history`, 8 carry a `delivered` report from
`claude-wrapper:board`.

The wrapper's own endpoint is the lower-level contract:

```
POST /api/1.0/sessions/<session-id>/answer   {"request_id": "<id>", "behavior": "allow"|"deny"}
→ 200 {"status": "answered"}
```

The endpoint is the contract; the wrapper listens on `localhost:18090`. ⚠️ **Take `request_id`
from `GET /api/1.0/sessions` (each row's `question.request_id`), never from the attention events
log or the feed.** Those print *store item ids*, a different namespace, and passing one to
`/answer` returns `409 no pending request`, which reads exactly like "already answered". This
plugin ships no caller; a manager's own one should validate both id shapes and fail loudly on a
non-2xx. `GET /api/1.0/sessions/<session-id>/question/<request_id>` reads one pending request.
⚠️ **A store answer is delivered only when its report says so.** An earlier version of this page
said a store answer on a headless permission card releases nothing; that predates the daemon's
board delivery. Read the delivery line, never the POST: `RECORDED` means the verdict is stored and
the worker may still be parked.

### The target, and when the manager does not act

**A gate is not withheld — it carries a `target`.** The attention controller computes, at raise, the
tier that must answer the item — `goal:<title>` → `topic:<title>` → `fleet` → `operator` — from the
producer's structural ownership (session → spawner → the task's goal → its declaring topic → fleet,
over `GoalScope.Subject`), and gives it an `escalate_at` for that tier: **goal 120 s, topic 300 s,
fleet 600 s**, and the operator is terminal with none. Nothing is taken off a surface and put back:
the item is `open` from creation to answer, so there is no window in which a card exists somewhere
other than a feed.

**The two surfaces partition the open set instead of racing for it.** The operator's board renders
exactly the items whose target is `operator` (an empty target reads as `operator`). A manager's gate
feed renders exactly the items whose target is its own subject: `scripts/gate-owner-filter.py` reads
the manager's own registration — `goal:<title>`, `topic:<title>`, `fleet` — and drops `operator`, an
empty target, and every other manager's subject. An operator-only form (`operator_only`, and the
forms `operatorTier()` classifies) targets the operator at raise with no deadline and never reaches a
manager.

**Three ways a card leaves a manager's feed, and they are not interchangeable.**

1. **The manager answers it.** The item closes; the answer reaches the worker through the usual
   delivery path.
2. **The manager leaves it.** It is not answered here, and it does not need a verb: the card climbs
   at its `escalate_at` and the tier above becomes its feed. Silence is not a decline, and it costs
   nothing — the deadline is the guarantee.
3. **The deadline passes.** The item's target moves **exactly one tier up** and `escalate_at`
   advances for the new tier; the item stays `open` throughout, so nothing is re-posted and the board
   reads the same item id. The chain terminates at `operator`, which never climbs. A target never
   descends, and a dedup re-push cannot lower one.

The fast path: every manager tier keeps its gate feed `Monitor` armed continuously and, on each
`hst:<item-id>` line, dispatches `supervisor:gate-answerer` in the background in that same turn
(`commands/steps/attention-watcher.md`). The answerer runs `claude-wrapper gate-answer-check`, applies
the rubric above to what passed, and answers the card `allow` — or leaves it. A card it leaves
(`operator` tier, not this manager's worker, no readable brief, any clause it cannot verify) climbs
to the tier above at its deadline; the answerer never denies.

The check also refuses, mechanically: a `--self` that is not the running session's own
`CLAUDE_CODE_SESSION_ID`, or is not a session id at all; a `role: human` session; any tool outside
`Bash`, `Write`, `Edit`, `MultiEdit`, `Read`, `NotebookRead` (an `mcp__*` call, `WebFetch` or
`Agent` reaches something the classifier cannot read); a card whose tool differs from the park's; a
card older than its park, or either timestamp missing; any input cut at the 2000-char display cap;
a `Write`/`Edit`/`MultiEdit` whose target is outside the worker's cwd and `/tmp`, or under
`~/.claude`; and a `Bash` call that runs unseen code — an interpreter handed a file, a module or
stdin, any non-shell inline program, a shell `-c` body that is not itself allowlist-tier, a path
script, an unspaced `bash<x.sh`, and the launchers `xargs`, `find -exec`, `env -S`, `uv run`/`npx`
and `git -c alias.*`/`!`. `make`, package-manager scripts and `go run` stay `manager` tier on
purpose (they build the worker's own worktree; clause (a) still applies). Each manager keeps a
ledger of the items it checked (`${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/gate-answer/<session>.json`;
env overrides are honoured only under `~/.claude/state` or the service root), so a feed re-arm
never judges a card twice.

⚠️ **`--answer --expect <hash>` binds the judgment to the re-check, not the answer to the park.**
The store answer carries no `request_id` its carrier honours: claude-wrapper's
`BoardDelivery.answerFor` settles the producer's CURRENT park, refusing only a card created more
than 5 s before it. A worker that parks a new call between the re-check and the daemon's poll can
receive the allow. The end-to-end binding needs the request id carried through — the store's answer
route already accepts `request_id`; `board.go` must compare it with the park's before settling.

⚠️ **A permission answer's delivery can still claim the operator's voice.** Two carriers race on an
answered permission card. claude-wrapper's board delivery settles the park with the bare verdict
(`pkg/board.go`: `Answer{Behavior: decision}`, no text). attention-controller's watcher can carry
the same card first: for a pane-less session it hands the card to its headless arm, which writes a
turn opening *"The operator answered on the attention board."* with `allow` as the answer. Measured
2026-11-18 over the last 60 answered permission cards: of the 11 delivered to headless sessions, 7
were carried by `watcher:attention-watcher` and 4 by `claude-wrapper:board`. The verdict is right
either way; the attribution in that turn is the controller's to fix.

## A worker's closer pick — the second row the answerer takes

`PicksEnabled` in `pkg/attentionanswer` (`Config`, default `true`) is the kill switch. The answer
is posted with `answer.answerer: manager`, and every carrier that delivers a card answer reads it:
attention-controller's pane carrier types `Manager answer, via supervisor: <label> [<id>]`
(`pkg/pane-carrier.go`), its headless arm opens the resumed turn with the same prefix
(`pkg/headless-answer.go` `AnswerTurnText`), and claude-wrapper's message arm delivers it under
`Manager answer, via supervisor:` (`pkg/board.go` `messageAnswer`) — never in the operator's voice.
⚠️ Those carriers need attention-controller v0.104+ and claude-wrapper v0.45+; an older carrier
ignores the field and voices the answer as the operator's, so set the flag to `False` if either
is rolled back.

A separate row from the permission tiers above, so the two are measured apart: a permission
answer is a `permission` card carrying `decision: allow`; a pick answer is a `message` card whose
`answer` is text starting `Manager answer, via supervisor:`. Both carry `answered_by:
supervisor:gate-answerer`, and the pick also writes `answerer_kind: manager` on the worker's
answer marker, so neither is counted as the operator's.

The `via` field in `permissions.jsonl` names the arm that answered, so a gate-answerer answer is not read as the operator's. claude-wrapper's board (`pkg/board.go`, `BoardDelivery.settle`) reads the store item's `answered_by` and records:

| `answered_by` | `via` | Arm |
|---|---|---|
| `supervisor:gate-answerer` | `gate-answerer` | the gate-answerer's store answer |
| `attention-board` | `wrapper` | an operator board click |
| *(a by-hand `answer_permission`)* | `wrapper` | a manager calling `answer_permission` directly — never touches the store |

A `question`-kind park answered through the gate-answerer therefore records `(via: gate-answerer, decided_by: store)`, distinguishable from a board click (`wrapper`, `store`) and a by-hand answer (`wrapper`, `manager`).

The **`question` kind takes this same rubric — there is no second one.** A headless worker's parked `AskUserQuestion` is judged by the two clauses below (the recommended option is work the brief already names, and is not scope-changing) and by the same always-left list — **except its hook-menu entry**, which names a *tab* modal answered by keystroke; a headless worker's park is not a modal, and answering it by text is exactly what this kind exists to do. `agents/gate-answerer.md` step 5c is the procedure. The answer is the one difference: a question is posted as **`deny` + `Manager answer, via supervisor: <label>`**, never `allow` — `allow` would let the tool run in a tty-less session and wait ~11 minutes before the worker exits unanswered. `decide_question` has already enforced exactly one question, not `multiSelect`, exactly one recommended option, no operator-only class, a readable brief and exactly one stamping page, so the answerer re-derives none of it.

| Card | Answered with | Answered when |
|---|---|---|
| `answer_mechanism: message`, `interrupt_class: pick`, `producer_kind: session`, not a hook menu | its **one** recommended option (`recommended: true`, or a label carrying `(recommended`), as `Manager answer, via supervisor: <label>` | the worker is this manager's own or adopted, carries no operator hold (`session-holds.json` — the operator's durable do-not-work mark, still live and still checked for pick cards), the card is not `operator`-tier, has exactly one brief, and the recommended option is work that brief already names and does not change its scope |

**Always left for the operator**, whatever the recommendation — `pkg/gateanswercheck`'s
`pickDeny` (the Python `PICK_DENY`), matched over the payload, the context and every option label: prod or a deploy, a
merge or release (a tag, a publish), a delete, a force push, secrets or credentials, a live trade,
a TDR, any `approve:`. Also left: an `approve`-class card that is not a routine `command-approval:` card (see the next section), a pick with no recommended option or
with several, a hook menu (a **tab** `AskUserQuestion` modal in a manager's own pane — answered by keystroke, never by text; a headless worker's *park* is a different artifact and **is** answered by text, under the `question` kind), a
pick whose producer is not a worker session, and any pick whose scope the answerer cannot tie to
a line of the task file. *Not scope-changing* means what rubric clause (c) above means, plus: it
does not abort, complete, hold or defer the task.

The answer goes through the same store-card path — `claude-wrapper gate-answer-check --answer`, which
re-checks and then runs `claude-wrapper attention-answer answer <id> --answer-text "Manager answer, via
supervisor: <label>" --answerer manager`. `claude-wrapper attention-answer` refuses `--answer-text` while
`PicksEnabled` is false, refuses any answerer other than `operator` / `manager`
(`--answerer` has no default), and refuses the `supervisor:gate-answerer` arm unless it answers as
`manager`. The attention-controller carries it (carrier `watcher:attention-watcher`: typed into a
tab worker's pane, or a resumed turn into a headless one); measured 2026-11-18, of the store
history's 21 answered pick cards 17 carry a `delivered` report from that carrier (1 `failed`, 3
none).

## A routine approve-run card — the third row the answerer takes

A headless worker's parked command reaches the operator as a `command-approval:` card, and
`attention-controller#413` targets it at `goal:<the manager's subject>` so the goal manager can
answer it. `claude-wrapper gate-answer-check` answers it only when all four mechanical clauses hold —
there is no rubric here, because the command tier is the classifier's answer, not the model's:

| Clause | Enforced by | Fails as |
|---|---|---|
| the key | `dedup_key` starts `command-approval:` (the class alone is self-report) | `escalate` |
| the target | the stored `target` is `goal:<a goal this manager serves>`, from `--self` | `escalate`, naming `target` |
| the command tier | the fenced command re-classifies `manager`/`allowlist` via `claude-wrapper permission-tier` `tier_for("Bash", …)` and runs no script file | `escalate` — `operator tier`, `script file`, or `unresolved` on error/timeout |
| the option | exactly one `recommended` option | `escalate`, naming the option |

⚠️ The answer is the **bare** label (`run it`), not `Manager answer, via supervisor: run it`:
`attention-controller` `cmd/approve-run` `verdict()` releases only when the stored `answer.value`
starts with `run it`. `--answerer manager` carries the manager voice, not the text.

## Standing grants — asking once for a permission you will keep hitting

A session that hits the same gate repeatedly pays one operator answer per hit. A
**standing grant** collapses that to one answer: `claude-wrapper standing-permission request`
posts a single card for a permission key, and after `ANSWERED: yes, standing` stores the
grant at `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/standing-permissions/<key>.json`. `check` is the consuming half;
a grant written at the legacy `~/.claude/state/standing-permissions/<key>.json` before the move is still read, so an
existing grant keeps releasing its call (`revoke` removes it from either location).

```
request --key <key> --tool <tool> --input <value> [--action <label>] [--wait N]
check   --key <key> --tool <tool> --input <value>
revoke  --key <key>
show    [--key <key>]
```

- **The guard is `claude-wrapper permission-tier`, never a second classifier.** `request`
  refuses any action that classifies `operator` and writes nothing; `check` re-runs the
  classifier on the LIVE call, so a hand-written or stale store file cannot release an
  operator-only action. An unreadable entry, a filename/key disagreement or a missing
  `card_id` all read as no grant.
- **A `no`, an unanswered card, a decline or an unattributable answer writes nothing** and
  leaves the gate exactly as it was. Only `ANSWERED:` with the standing option releases.
- **The store is outside the vault on purpose.** A grant in task frontmatter would be
  auto-committed and pushed with no review; `~/.claude/state/` is a local fact that
  survives the session. It is also not a `~/.claude/settings*.json` write, which the
  `permission-grant` form makes operator-only by itself.
- **Re-asking per action instead of asking once is a documented deviation.** This section is the rule's single home; `commands/goal-loop.md` § Manager contract, `commands/steps/rules.md` and `skills/supervising-workers/SKILL.md` point here.
- **One consumer today:** `docs/subject-resolution.md` § The phase precondition lets a
  loop run `/vault-cli:execute-goal` when a stored grant exists. The parked-call read-back
  is not here — `server/supervisor.mjs` is the deprecated MCP server and permission work
  belongs in `bborbe/claude-wrapper` (repo `CLAUDE.md` line 29).
- ⚠️ **Known gap:** the provenance binding is card-id → answer, not card-id → key, so an
  entry citing *another* real answered standing card still passes `check`. Closing it
  needs a store lookup by `dedup_key`, which the item endpoint does not serve for closed
  cards.

## A tab worker's permission gate — the decided path (2026-11-29)

**Decision: it reaches a manager, through the attention store and the `PermissionRequest` hook. It does not stay with the operator.**

The hook is declared in `hooks/hooks.json`, and its own description states the path:

> `PermissionRequest`: carry an attention-store answer into a live permission prompt, so a manager can relay the operator's decision without the operator opening the worker's tab. The command is the Go `attention-controller-permission-answer-hook` binary … which holds ONE stream subscription instead of the 2 s poll the retired script ran — an operator's answer reaches the gate on the store's write.

The command is:

```
if [ -x "$HOME/.local/bin/attention-controller-permission-answer-hook" ]; then exec "$HOME/.local/bin/attention-controller-permission-answer-hook"; fi; echo 'permission-answer-hook: not installed — allowing the prompt to reach the operator' >&2; exit 0
```

Three facts follow, and each is quoted from source rather than assumed:

1. **A tab worker's prompt is a live prompt, and the hook runs on it.** The hook is `PermissionRequest`-matched, so it fires for a tab worker exactly as for a headless one — the tab is where the prompt is rendered, not a different gate type.
2. **The answer is carried from the store, not from the pane.** `attention-controller-permission-answer-hook` streams the store and hands the stored answer to the waiting prompt, so the party that writes the store record is the party that answers — no keystroke in the worker's pane is required.
3. **A manager may write that record only within its tier.** `claude-wrapper attention-answer`'s `cmd_answer_permission` runs `permission_tier_refusal(item, answered_by)` **before** the store is written and refuses with *"an operator-tier gate is the operator's"*. So the path exists for every manager-tier gate and is closed for every operator-tier one — which is the boundary `## The operator-only class` above already draws.

**What this does not claim.** The board renders no answering control on a tab worker's card (the 2026-10-01 narrowing); that is a *render* fact and says nothing about the store. A manager answers through `claude-wrapper attention-answer answer <item_id> --decision allow|deny`, not through a board button.

**`AskUserQuestion` is owned by the menu-answer hook, not this one.** `hooks/hooks.json` also declares an `AskUserQuestion`-matched `PermissionRequest` group running `attention-controller-menu-answer-hook`; the unscoped group above still matches the event, but `attention-controller-permission-answer-hook` returns immediately when `tool_name == AskUserQuestion` (`attention-controller` `cmd/permission-answer-hook/main.go:1095-1100`, shipped in v0.179.1), so it never waits on or answers a menu card. The menu hook alone owns `AskUserQuestion`: a detached dtach session gets its board answer as `updatedInput`, an attached session's menu stays in the terminal, and every other tool keeps the permission hook's path.

Load this page, with the rest of `docs/`, via `/supervisor:read-guides`.
