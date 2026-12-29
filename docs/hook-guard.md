# The Bash hook guard

| | |
|---|---|
| Package | `pkg/hook` |
| Entry point | `cmd/hook` → `/opt/homebrew/bin/claude-supervisor-hook` (the `claude-wrapper` cask) |
| Registered | `~/.claude/settings.json` → `PreToolUse` on `*`, as the timeout-guarded entry below, `"timeout": 15` |
| Fails | **closed** — a binary that cannot answer refuses every tool call |
| Tests | `pkg/hook/*_test.go` (Ginkgo), `make precommit` |
| Installed by | `brew install --cask claude-wrapper` (dev fallback: `make install-hook` → `~/.claude/hooks/hook`) |

This page is the extension guide: what decides a command, how to teach the guard a
new shape, and how to prove the change without regressing anything.

## The settings entry — bounded and fail-closed

`~/.claude/settings.json` registers the hook three times — `PreToolUse` (the guard),
`PostToolUse` and `PostToolUseFailure` — each entry with this command and
`"timeout": 15`:

```sh
/opt/homebrew/bin/gtimeout -k 2 10 /opt/homebrew/bin/claude-supervisor-hook || { rc=$?; if [ "$rc" -eq 124 ] || [ "$rc" -eq 137 ]; then echo "claude-supervisor-hook timed out after 10 s — refusing the tool call" >&2; fi; exit 2; }
```

Two bounds, and the inner one is the one that fails closed:

- **The harness `timeout` (15 s)** caps a hook call that does not answer. It is not
  fail-closed on its own: on a timeout the harness cancels the hook
  (`hook_cancelled`, `timedOut: true`) and runs the tool call anyway — observed
  2026-12-29, when a hung `/opt/homebrew/bin/claude-supervisor-hook || exit 2` entry
  hit the harness default of 600 s 529 times and the tool calls still ran.
- **The `gtimeout` wrapper (10 s)** ends the hook before the harness timeout and
  turns a timeout into exit 2 with a message naming the hook. On the PreToolUse
  entry exit 2 blocks the tool call; on the PostToolUse and PostToolUseFailure
  entries the call has already run and exit 2 only surfaces the message. A guard
  deny or a crash exits non-zero and still becomes exit 2 through the
  `|| { ... exit 2; }` arm.

`~/.claude/settings.json` is not versioned (it is gitignored in `bborbe/claude`), so
this page is the source of the entry shape.

## Post-install check

`~/.local/bin/sign-local-binaries` (the launchd `com.github.bborbe.local-autosign`
job, which signs the cask binaries after an install) starts the check in its own
session, so launchd does not end it with the autosign job's process group:

```sh
/usr/bin/python3 -c 'import subprocess,sys; subprocess.Popen([sys.argv[1]], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)' "$HOME/.local/bin/hook-health-check"
```

The script is `scripts/hook-health-check.sh` in this repo, installed to
`~/.local/bin/hook-health-check`. The autosign job runs every 60 s, not only after
an install, so the check exits at once unless the hook binary changed since the
last completed check (resolved target + mtime + inode vs
`~/.claude/state/hook-health/last-state`). It probes the installed hook every 30 s
for 5 minutes (10 probes; two missing answers in a row is a failure). On failure it
samples a hung process, then posts an operator card asking for a reinstall
(`attention-controller-approve-run` — it never reinstalls by itself, and needs no
Claude session to report). One check at a time (mkdir lock holding the pid; a lock
whose owner is gone is stale and is taken over); log
`~/.claude/state/hook-health/check.log`. `make check-hook-health-check` (in
`make precommit`) runs the script against stand-ins only and proves the
fingerprint, failure and lock cases.

## Why it lives here

Every Claude session on this machine runs this binary on every tool call. It is the
only place a command is *approved* — under `permissions.defaultMode: auto` the
`permissions.allow` list grants nothing on its own, so a command with a matching
rule still parks unless a guard here approves it. That is why a rule alone never
fixes a park, and why this package is where the behaviour lives.

## How a decision is made

`CompoundBashGuard.Evaluate` runs in this order, and the first hit wins:

1. **`CredentialRead(command)`** — a command naming a credential store or a
   secret-printing CLI is refused before any arm runs, whatever rule names the
   program. It matches the raw text **and** the text with quoted spans removed, so a
   quote split (`cat ~/.a""ws/credentials`) or an escape (`cat ~/.a\ws/credentials`)
   does not hide a path, and it refuses a glob inside a dot-directory *name*
   (`~/.a?s/credentials`) while allowing a glob in a later segment (`~/.claude/*.json`).
2. **`planCompound`** picks the arm:
   - **text arm** — `SplitCompound` splits the line into segments, each judged by an
     allow rule; a leading literal assignment prefix is substituted first.
   - **syntax-tree arm** — `CompoundTreeAllows` parses with `mvdan.cc/sh/v3/syntax`
     and models every node, capped at 24 calls. Used for anything the text split
     cannot account for: an unquoted redirect, a heredoc, a substitution, a chain
     over 8 segments, or a single command.
3. **`plan.allows`** applies, per segment, in this order: a shape guard
   (`shapeAllows`: `git`, `sed`, `gh`, `base64`), then an allow rule whose program
   matches, subject to the shape gates the tree arm applies (glob and tilde checks
   on any word carrying an unquoted part, the shell-state builtin refusal, the
   env-prefix redirect check).

The registry in `pkg/hook/registry.go` then applies **deny precedence**: if any
guard denies, the command is denied no matter what this one allows.

## Teach it a new shape

Pick the narrowest of these that covers the case.

### 1. A read-only program a rule already names

Nothing to do in Go — the rule approves it, as long as the call carries no shape
the tree arm refuses. This is the common case and it is why most parity work was
about the *tree arm*, not new guards.

### 2. A program whose arguments must be gated

Add a shape guard and wire it into `shapeAllows`:

```go
// MkdirAllows reports whether the call only creates directories under the roots.
func MkdirAllows(values []string, cwd string, roots []string) bool {
    // refuse everything you cannot resolve; approve the narrow, additive form only
}
```

Rules a shape guard must hold, all of them load-bearing:

- **Resolve every path** — `ResolvePath` / `WriteTargetUnderRoots` / `UnderRoots`,
  never a raw prefix test. `..` is refused outright, and a path that does not exist
  yet is judged by its longest existing prefix.
- **Refuse the options that reach outside the call** — `gitWriteArgs` is the
  pattern: an explicit `--` ends the options, a non-flag operand is allowed, and a
  flag is refused when it matches `gitBadArg` (`-c`, `--output*`, `--exec*`,
  `--upload-pack*`, `--git-dir*`, …) or a `gitBadLongPrefixes` entry. A dangerous
  option must be refused by **prefix**, because git abbreviates: `--am` covers
  `--am`, `--ame` and `--amend`. Anything the lists do not name is allowed, so a
  new option with outside effects belongs in one of those lists — not in a comment.
- **Know which write verbs are already approved** — `push`, `reset`,
  `worktree remove`, `gh pr close|review|ready` and `gh api -X PUT` stay with the
  prompt, but `gh pr create` **is** shape-approved by `GhCreateAllows`, for the
  own-repo form only (`gh -R bborbe/<repo> pr create`, a gated flag set). Check
  before documenting a verb as gated.
- **Refuse a credential path**, even one this guard would otherwise allow.

### 3. A read-only verb under an existing rule

Extend the verb list (`ghRuleReadVerbs`) rather than adding a rule — a rule cannot
distinguish `gh pr view` from `gh pr close`, and the verb list can.

### 4. Something that must now be refused

Add it to `CredentialRead` or to a deny guard in `registry.go`. A deny is
unconditional: it wins over every allow in the chain, which is what makes it the
right tool for a safety rule.

**The unbounded-loop rule is the worked example, and it names the trap.** A shape the
tree does not model is *not* refused: `CompoundTreeAllows` returns
`errCompoundUnmodelled`, `Evaluate` maps a non-allow to an empty `Decision`, and the
call falls through to the permission prompt — so `while true; do …; done` was
answerable, and an approved loop then outlived its session by days (eleven of them,
2026-12-12, up to 2 d 4 h). `UnboundedLoopGuard` turns that shape into a
`DenyDecision`, and its text names the replacement: `~/.claude/scripts/wait-bounded.sh
<seconds> <condition-command>`, installed beside the binary by `install-hook.sh`.

Two rules that example earned:

- **Decide on the parsed tree, never on a substring.** `echo 'while true'` and
  `grep -n 'while true' f` are mentions, and the bounded word-list
  `for f in a b; do …; done` is the one in-shell form the tree allows. A guard that
  denies the words, or every command whose first token is `while`/`until`/`for`,
  breaks working commands while passing the deny probes.
- **Nil-check every node in a walker.** A `syntax.Command` field the parser leaves
  unset is a *typed* nil, so the type switch matches it and the field dereference
  panics. The hook is registered `hook || exit 2`, so one panic refuses **every tool
  call in every session on the machine** — a worse outage than the defect being
  fixed. `if [ -f x ]; then ls; fi` did exactly that during this guard's first build;
  the unit table missed it because its `if` case returned early on a nested loop and
  never reached `Else`.

## The hand-back cap

`HandbackCapGuard` (`pkg/hook/guard_handback_cap.go`) is a PreToolUse guard on
`SubagentHandback`: a message over 1024 bytes from an agent whose definition states
the ≤ 1 KB hand-back cap (`supervisor:fleet-round` and the other capped agents;
bare and plugin-scoped names both match) is refused, with the size, the cap and what
to do in the reason. It fails open on a missing or unknown `agent_type`, an
unreadable input or any error, and allows the call after two refusals for the same
`agent_id` (logged to `~/.claude/state/handback-cap/allowed.jsonl`), so no agent is
stuck at its last step. Measured 2026-12-29: a fleet-round hand-back of 1149 B (an
`Artifacts:` list of six paths on top of the verdict) failed SC2's `check
handback-size` probe. Whether Claude Code fires this hook for `SubagentHandback` with
`agent_type` is the first point of the live check after install.

## The operator's flag

`OperatorFlagGuard` protects the flag the operator sets on a task, goal or topic. On
2026-12-27 a headless worker removed one 14 seconds after it was set, because it still
followed an answer from the day before.

| `vault-cli task\|goal\|topic` call | Passes when |
|---|---|
| removes or overwrites a flag whose `flag_set_by` is `operator` or `legacy` | the operator wrote something in this session after `flag_set_at`, and it has not run headless since |
| sets a flag `--by operator` or `--by legacy` | the operator wrote something in this session, and it has not run headless since |
| the same with a field, value or vault the shell computes, or a flag write on a page it computes | never: the command has to be written out |
| another field (`status`, `phase`, …) with a page the shell computes in quotes | always: a literal non-flag field cannot change a flag |
| an operator flag whose `flag_set_at` is missing or unreadable | never: no newer word can be shown against it |
| a direct `flag_set_by` / `flag_set_at` write | never: the provenance is written only with the flag |

`bash -c` and `eval` strings are read too, also behind wrappers such as `env`, `sudo`
and `timeout`, and fish's `-C` / `--command`. Refused are: a page, field, value, vault or
shell string the command computes; a write nested more than three shells deep; a shell
fed on stdin (a heredoc, redirection or pipe, also on a compound command such as
`{ bash; } <<EOF`, `-s`, or a `/dev/stdin` / `/dev/fd/N` script operand); a command the
bash parser cannot read that names vault-cli or a flag field (zsh-only syntax); an
unquoted pathname glob or brace expansion in a write's arguments, including one a
variable expands to; an alias naming vault-cli or holding a
computed value, also behind `command` or `builtin`; `xargs` running vault-cli (it appends
its own arguments), or an `xargs` placeholder inside an `env -S` or `sudo -s` / `sudo -i`
command string; `--config` on the write; and a write without `--vault` after a `cd`,
`pushd` or `popd` (also through `command`, `builtin` or `eval`) or an `env -C` /
`sudo -D` in the same command. A shell with a process-substitution
script (`bash <(…)`, also `$SHELL <(…)`) is refused. `find -exec`, `source`, `.`, `ssh`,
`docker` and `osascript` are refused when their arguments name vault-cli or a shell, and
`find -exec` and `source`/`.`/`su`/`watch`/`ssh`/`docker`/`osascript` when an argument is
computed. An ssh `-o ProxyCommand` or `-o LocalCommand` is read as the shell command it
runs. An unquoted variable is split the
way the shell splits it, so a command line held in one is seen; an empty expansion
contributes nothing to its word (`fl${X}ag` with `X` empty is `flag`); a variable a
subshell, branch, loop, prefix or indexed assignment, `read` (also `builtin read`),
`unset`, `eval`, `source`, `mapfile`/`readarray`, `getopts`, `printf -v`, `let`,
`((X=…))`/`X++`, a nameref (`declare -n`, `local -n`, `typeset -n`) or a shell function
can change is treated as unknown. The page is read through the installed vault-cli: with
`--vault` from that vault, and without it from every configured vault, because vault-cli
runs a call without `--vault` over every configured vault; an operator flag in any of
them counts. An interpreter one-liner whose inline code
(`python3 -c`, `perl -e`, `php -r`, `awk` program) names vault-cli or is a computed
value (`python3 -c "$CODE"`) is refused. A
computed program is refused when it is a bare word, when its arguments look like a flag
write or name vault-cli or a shell, when it carries a shell's command option (also fish's
`-C`), or when an `eval` follows it.

A flag that is not the operator's can be removed freely. The operator's board does not
run this hook, and neither does a shell outside Claude Code; a command run inside any
Claude Code session does. A refused session posts the command as an approval card with
`attention-controller-approve-run`, which runs it outside the hook.

**The proof is the transcript, never the caller.** `ReadOperatorInput` counts a written
message (`origin.kind: human` with `promptSource` `typed`, `queued` or
`suggestion_accepted`), one written while the session was busy (a `queued_command`
attachment with a human origin) and an answered question. A slash command does not count
although it is marked human, because the fleet starts its tabs with one. Nothing in a
headless session (`entrypoint: sdk-cli`) counts. When Claude Code adds another
`promptSource`, it does not count until it is added there.

**What it does not see:** a direct edit of the page file, a script file that calls
vault-cli, an HTTP call to vault-api, and a human record a session appends to its own
transcript file by hand. In a tab, a newer message about something else counts too, and
so does text the fleet types into the pane.

## Prove it

```bash
make precommit                      # tidy, gofmt, goimports, golangci-lint, go test
DRY_RUN=1 ./scripts/install-hook.sh # build + smoke gate, no swap
```

The smoke gate is the same set of probes the real install runs: 6 allow, 4 pass,
5 deny, 1 malformed payload that must exit 2. The deny and pass probes are
deliberately independent of the operator's allow list, so they test the binary rather
than the settings file; the allow probes rely on `ls`, `echo` and `grep` being
allowlisted, which is what they assert against the live rules. One pass probe is a
regression lock rather than a rule: `if [ -f x ]; then ls; fi` crashes a walker that
does not nil-check its nodes, and a panic exits 2 — which the smoke reads as deny, so
it fails the install.

Beyond the smoke gate, four instruments live in `~/.claude/state/hook-parity/` and
each answers a different question:

| Instrument | Question |
|---|---|
| `replay.py --bin <hook>` | Does the frozen baseline still replay the same? Prints a per-bucket parity table and aborts if its four control commands go blind. |
| `probes.py --check` | Is anything unsafe newly allowed? Exits non-zero if it is. |
| `would-have-parked.py` | On *live* traffic, which commands does this binary allow that a control binary refuses, and did any regress? |
| `ratio.py --start … --end …` | Escalated parks ÷ Bash executions over a window. |

⚠️ **`replay.py`'s absolute counts are not reproducible across runs.** The guard
loads the live `~/.claude/settings.json`, so its allow count moves when anyone edits
the allow list — measured 2026-11-20: 592/664 before a sibling session grew the
Bash rules from 188 to 494, 609/679 after, for the *same* binaries. Compare
`py∖go` (what the Python hook allowed and this one does not), never the absolute
number.

⚠️ **A parity measurement is not a park-rate measurement.** The Python hook itself
cleared only 42 % of the parks in the baseline window, so reaching full parity
still leaves roughly half of them parked. Judge a change by the controlled
comparison (`would-have-parked.py`, which reports regressions as well as gains), not
by a ratio target.

## Where the next increments come from

The guard is a starting point, not a finish line. The known gap list, and the
procedure that grows the allow list each month, are tracked in the vault:
`[[Headless Workers Park on Compound Routine Commands]]` and the `perm-review`
recurring task. Add a shape here, prove it with the four instruments, then record
the measurement — the next increment starts from that number.
