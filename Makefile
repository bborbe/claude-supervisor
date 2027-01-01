default: precommit

# ── Go `check` subcommand (pkg/check, cmd/check) ─────────────────────────
#
# The ported lint checks run as Go, not Python. Each check target below calls the
# same `check` dispatch the installed `claude-wrapper check <name>` exposes;
# `make precommit` builds the small cmd/check binary once and reuses it, so CI
# (which runs `make precommit`) needs no pre-installed binary.
CHECK_BIN ?= $(CURDIR)/.bin/claude-check
CHECK_SRCS := $(wildcard pkg/check/*.go cmd/check/*.go) go.mod go.sum

$(CHECK_BIN): $(CHECK_SRCS)
	@mkdir -p $(dir $(CHECK_BIN))
	@go build -o $(CHECK_BIN) ./cmd/check

check-versions: $(CHECK_BIN)
	@$(CHECK_BIN) versions

check-changelog: $(CHECK_BIN)
	@$(CHECK_BIN) changelog

# CHANGELOG.md grows a section per release and is never pruned, so it eventually crosses
# the release watcher's 1 MiB read cap — and the watcher then drops the whole repo from
# every poll cycle, so no release can be cut at all (measured 2026-10-13: 1 056 367 bytes,
# `repo dropped from cycle … too large` on every cycle). This fails while there is still
# runway, naming the remedy, so the cap can never be crossed silently again.
check-changelog-size: $(CHECK_BIN)
	@$(CHECK_BIN) changelog-archive --check

# The cask's post-install guard. A quarantined, non-notarised binary is refused by
# Gatekeeper BEFORE `main`, so the daemon holds a pid, never binds :18090, and the
# fleet loses its supervisor while launchd still says `running` (measured 2026-12-14:
# EXIT=124, 7 fds, no sockets). The strip used to be `must_succeed: false`, which is
# how that install stayed silent. This also fails if a codesign step or a binary
# stanza returns (inside the cask sandbox codesign always prints "no identity found";
# a binary symlink is unlinked on every upgrade), if homebrew_casks or the
# push-cask.sh step is gone, and on macOS it runs the strip step against fixtures —
# clean, quarantined, unremovable quarantine.
check-cask-install-guard:
	@bash scripts/check-cask-install-guard.sh

# The post-install hook health check (scripts/hook-health-check.sh) — static and
# behavioural gate against stand-ins only, never the live hook binary.
check-hook-health-check:
	@bash scripts/check-hook-health-check.sh

# The changelog fold, caught BEFORE the push. The same script runs in CI as a
# warning (`changelog-unreleased-fold-guard.yml`), but a blocking CI check must
# fail the run, and a failed run mails the operator — and this repo cuts a release
# on every merge, so a branch folds within minutes of going stale and the check
# fires on nearly every push (measured 2026-11-02: 15 folds, 15 mails in 29 h).
#
# ⚠️ It hangs off a PRE-PUSH HOOK, not off `precommit`. The guard reads the
# CHANGELOG from a COMMIT (`git show <ref>:CHANGELOG.md`), so at `precommit` time
# it evaluates the previous commit — the one thing that cannot fold. Only after
# the commit does `HEAD` carry the bullet under test. `make hooks` installs it
# (`core.hooksPath`), once per clone; every worktree of that clone then gets it.
hooks:
	@git config core.hooksPath scripts/hooks
	@echo "core.hooksPath = $$(git config core.hooksPath) — pre-push fold guard installed"

# Manual form, for when the hook is not installed. Runs against the committed HEAD.
check-changelog-unreleased-fold:
	@CHANGELOG_ROOT=$(CURDIR) CHANGELOG_BASE_REF=origin/master \
	  bash "$${FOLD_GUARD:-$$HOME/.claude/plugins/marketplaces/coding/scripts/check-changelog-unreleased-fold.sh}"

# Rotate the oldest released sections into CHANGELOG-archive.md. Idempotent — a second run
# reports `nothing to archive`. Both byte limits live in pkg/check/changelog_archive.go.
changelog-archive: $(CHECK_BIN)
	@$(CHECK_BIN) changelog-archive

check-spawn-mode: $(CHECK_BIN)
	@$(CHECK_BIN) spawn-mode

check-spawn-keys: $(CHECK_BIN)
	@$(CHECK_BIN) spawn-keys

check-spawn-target: $(CHECK_BIN)
	@$(CHECK_BIN) spawn-target

# `/supervisor:open` is a thin caller of the wrapper's open endpoint. Fails if it regains a
# spawn path of its own (the 2026-11-18 defect class) and fails if it loses the endpoint call.
check-open-hand-run: $(CHECK_BIN)
	@$(CHECK_BIN) open-hand-run

check-worker-target: $(CHECK_BIN)
	@$(CHECK_BIN) worker-target

check-recording-step: $(CHECK_BIN)
	@$(CHECK_BIN) recording-step

check-bucket-clause: $(CHECK_BIN)
	@$(CHECK_BIN) bucket-clause

TEST_WRAPPER_BIN ?= $(CURDIR)/.test-bin/claude-wrapper

check-content-key-formula: $(CHECK_BIN) $(TEST_WRAPPER_BIN)
	@CLAUDE_WRAPPER_BIN="$(TEST_WRAPPER_BIN)" $(CHECK_BIN) content-key-formula

check-subject-write-scope: $(CHECK_BIN)
	@$(CHECK_BIN) subject-write-scope

check-provenance-sentence: $(CHECK_BIN)
	@$(CHECK_BIN) provenance-sentence

check-necessity-templates: $(CHECK_BIN)
	@$(CHECK_BIN) necessity-templates

check-inflight-limb: $(CHECK_BIN)
	@$(CHECK_BIN) inflight-limb

check-goal-row-clause: $(CHECK_BIN)
	@$(CHECK_BIN) goal-row-clause

check-topic-goal-row-legend: $(CHECK_BIN)
	@$(CHECK_BIN) topic-goal-row-legend

check-budget: $(CHECK_BIN)
	@$(CHECK_BIN) budget

# The production .py count ratchet: fails when the production .py count rises above the
# committed baseline. Lists the tracked `.py` files of the checked-out tree (`git ls-files
# --cached`, so untracked or gitignored files never count; not origin/master, which a CI
# pull-request checkout may lack) and excludes any path with a `testdata/` segment.
check-py-count: $(CHECK_BIN)
	@$(CHECK_BIN) py-count

# Tighten the production .py baseline after a landed deletion — rewrites
# scripts/py-count-baseline.json from the checked-out tree. Commit the result.
update-py-baseline: $(CHECK_BIN)
	@$(CHECK_BIN) py-count --update

check-gate-class-order: $(CHECK_BIN)
	@$(CHECK_BIN) gate-class-order

check-step-when: $(CHECK_BIN)
	@$(CHECK_BIN) step-when

# The round's row split is written in four places and they must agree — the first cut of the
# 2026-11-19 row move edited three and left the fourth re-owning a moved row to the manager.
check-round-split: $(CHECK_BIN)
	@$(CHECK_BIN) round-split

# The fleet round's chat print is the one-screen `<round>.screen` and the manager never
# reads `<round>.render`. Static docs contract by default; `--screen/--render/--board`
# validates a live round.
check-fleet-screen: $(CHECK_BIN)
	@$(CHECK_BIN) fleet-screen

check-manager-proposal-row: $(CHECK_BIN)
	@$(CHECK_BIN) manager-proposal-row

check-checkbox-regex-drift: $(CHECK_BIN)
	@$(CHECK_BIN) checkbox-regex-drift

check-handback-keys: $(CHECK_BIN)
	@$(CHECK_BIN) handback-keys

# In fleet-handback the manager reads only <round>.screen and <round>.digest — no other file
# there, no listing of the folder. The rule is stated positively in the manager-facing steps
# (and the drive-leg step says it is the delegate's), with the receipt commands that answer
# whether a round is finished or in flight.
check-handback-reads: $(CHECK_BIN)
	@$(CHECK_BIN) handback-reads

# The hand-back contract's ≤ 1 KB cap was prose only until 2026-11-17 — every leg could exceed
# it on every round and nothing failed. This measures each registered leg's own `<output_format>`
# fence (minus the lines the contract declares variable) against the cap.
check-handback-size: $(CHECK_BIN)
	@$(CHECK_BIN) handback-size

# The round's hand-back must read the gate's exit code. Pins that the `check-handback-size.py`
# invocation is not piped, captures `gate_rc=$?`, and is not deleted — an unread `$?` is silent.
check-round-gate-exit-code: $(CHECK_BIN)
	@$(CHECK_BIN) round-gate-exit-code

check-round-overlap: $(CHECK_BIN)
	@$(CHECK_BIN) round-overlap

check-drive-ledger-writes: $(CHECK_BIN)
	@$(CHECK_BIN) drive-ledger-writes

check-drive-audit-budget: $(CHECK_BIN)
	@$(CHECK_BIN) drive-audit-budget

check-fleet-sweep-budget: $(CHECK_BIN)
	@$(CHECK_BIN) fleet-sweep-budget

check-topic-sweep-budget: $(CHECK_BIN)
	@$(CHECK_BIN) topic-sweep-budget

check-topic-loop-no-wakeup: $(CHECK_BIN)
	@$(CHECK_BIN) topic-loop-no-wakeup

check-topic-act-predicate-gate: $(CHECK_BIN)
	@$(CHECK_BIN) topic-act-predicate-gate

# Both act legs lost the pre-dispatch save's SAVED line and exit code behind `2>&1 | tail -1`
# (measured 2026-12-13 on sessions d8c941d1 and 1057c1cf), so a failed save was indistinguishable
# from a successful one in every round's transcript. The four save call sites must run unpiped,
# echo SAVE_EXIT=$?, and keep the warning that forbids the discard.
check-save-output: $(CHECK_BIN)
	@$(CHECK_BIN) save-output

check-drive-unverifiable-paste: $(CHECK_BIN)
	@$(CHECK_BIN) drive-unverifiable-paste

# A round drafts its nudges into the payload and sends them from its own session, and
# nothing compared the two. Measured 2026-11-11 (`2026-11-11T08-51-29Z`): 5 drafted
# recipients, 0 sent, and the round still read as complete -- `Sent: 0` renders exactly
# like `Sent: 5`. The ledger stamps at draft time, so the miss suppresses the next round
# and step 5b then closes the row.
check-drive-nudges-sent: $(CHECK_BIN)
	@$(CHECK_BIN) drive-nudges-sent

# A freeable tab row that is reaped is not thereby closed -- the reap is a message and the
# close is the FREEABLE TABS step. The 2026-11-12 round queued a reap for a row the same
# payload listed with a resolved pane link and never attempted the close; `pane 46` appears
# zero times in that transcript, so no refusal token exists either. Static half only here
# (the round supplies --drive at runtime); it fails when the step stops naming its line or
# this check, or when output-shape stops mandating the line.
check-freeable-tabs-acted: $(CHECK_BIN)
	@$(CHECK_BIN) freeable-tabs-acted

# A finished headless (`sdk-cli`) worker cannot self-close: `claude-wrapper self-exit`
# proves a terminal and always answers `SELF-EXIT: stay` for one, so the round must close it
# through the close command. Measured 2026-11-10: a finished worker sat idle 45 minutes with
# its PR merged, and the reap leg only drafted a message it could never act on.
check-headless-reap-close: $(CHECK_BIN)
	@$(CHECK_BIN) headless-reap-close

# The round's delegate rule sends everything that is not the sweep to a sub-agent, and rows 5b
# and 5c are exactly that — yet they are the only two rows that ACT. Without the carve-out the
# round delegates them read-only and prints a count it was told to print — measured 2026-11-01, a
# round instructed its sub-agent to print `opened=0` and resumed none of the 8 rows it read `resume`.
check-acting-legs: $(CHECK_BIN)
	@$(CHECK_BIN) acting-legs

# The open leg hands `/supervisor:open` the row's raw `name`, never the `shlex.quote`d `action`:
# `Skill` runs no shell, so the escape survives literally and an apostrophe title reads as
# `SESSION UNREADABLE` — measured 2026-11-18, round 1795018507 selected 5 and refused exactly the
# one row whose title contains an apostrophe.

check-own-parks-routing: $(CHECK_BIN)
	@$(CHECK_BIN) own-parks-routing

# The topic act leg resolves the keeper at `--tier topic`, then dispatches the goal-drive leg,
# whose gate tier is an INPUT. Unnamed it asks as `goal`, one rung below the keeper, answers
# `report topic` and holds every row — the measured zero-act round (2026-12-01).
check-takeover-tier: $(CHECK_BIN)
	@$(CHECK_BIN) takeover-tier

check-wrote-nothing: $(CHECK_BIN)
	@$(CHECK_BIN) wrote-nothing

# A goal closes on its own SC + DoD alone and leaves its linked tasks untouched: the closure
# surface carries none of the abort-at-close tokens (Step 0b, `status aborted`, `task remove`,
# `unlink`, `aborted at close`, `linked-tasks-only`) and goal-closure.md states the new rule.
check-goal-closure-no-abort: $(CHECK_BIN)
	@$(CHECK_BIN) goal-closure-no-abort

check: check-manager-allowlist check-topic-goal-row-legend
	@for f in server/*.mjs scripts/*.mjs; do [ -e "$$f" ] || continue; case "$$f" in *.test.mjs) continue ;; esac; node --check "$$f" || exit 1; done; echo "  server + scripts modules parse"
	@python3 -c "import json;[json.load(open(f)) for f in ['.claude-plugin/plugin.json','.claude-plugin/marketplace.json','server/package.json','server/policy.json','server/manager-allowlist.json']]" && echo "  manifests parse"
	@test ! -e .mcp.json && test -f README.md && echo "  plugin files present"

# The plugin's hook windows are copies of attention-controller's one definition
# (`pkg/windows/windows.json`) because a hook manifest is static JSON and cannot
# import Go. This target runs the Go spec (`pkg/workerquestion/hookwindows_test.go`),
# which reads the canonical file at the pinned release and fails when the copies
# disagree, so a definition change without a plugin update is a red check rather
# than a silent regression. Needs network: an unreadable definition FAILS here
# (`WINDOWS_CHECK_OFFLINE=1` is the knowing opt-out).
.PHONY: check-windows
check-windows:
	@go test -count=1 ./pkg/workerquestion -run TestWorkerQuestion -args -ginkgo.focus="hook windows match the shared definition" && echo "  hook windows match the shared definition"

# Two artifacts, one policy: `server/manager-allowlist.json` is what the server matches against,
# `docs/permission-allowlist.md` is what a human reads. Without this check they drift silently and
# in the worst direction — the doc is the half a reader trusts, the JSON is the half that decides.
check-manager-allowlist: $(CHECK_BIN)
	@$(CHECK_BIN) manager-allowlist

# ⚠️ The guard the suite's own failure cannot give you, and the reason it is a target rather
# than another paragraph of the note below. With `server/node_modules` absent, `node --test`
# emits one `ERR_MODULE_NOT_FOUND` per module it cannot load — three here (`undici`, for
# `cluster-spawn.test.mjs`; the Agent SDK, for `mode.test.mjs` and, through the DYNAMIC
# `await import('./mode.mjs')` at `shipping-settings.test.mjs:45`, for that file too) — and
# then aborts before running a single test. Three module errors read as three broken tests,
# which is how they were read on 2026-10-14: a worker concluded the baseline was red and filed
# a task against a repo that was green. The note below is a comment; this is what `make` prints.
#
# It installs missing deps itself (2027-01-01): the github-update-go agent runs `make precommit`
# in a fresh clone with no prior `npm install` (CI does that in a separate workflow step), so a
# check that only reported the gap failed every run there. It asks node to load the packages
# rather than testing for the directory: an interrupted install leaves a partial
# `server/node_modules` behind, which a directory test would accept. `--no-package-lock` keeps
# an untracked `server/package-lock.json` out of the worktree. `--ignore-scripts` because a
# manager may approve `make test` (docs/permission-allowlist.md § Test runs). A failed install
# still fails the target with npm's own error.
#
# ⚠️ It hangs off `test`, not off `precommit`, because `test` is the single point every path
# that runs the suites goes through — `make test` and `make precommit` alike. Wiring it into
# both would be two homes for one rule.
SERVER_DEPS_LOAD = cd server && node --input-type=module -e "await import('undici'); await import('@anthropic-ai/claude-agent-sdk'); await import('@modelcontextprotocol/sdk/server/index.js')"

check-server-deps:
	@if ! ($(SERVER_DEPS_LOAD)) 2>/dev/null; then \
		echo "server dependencies are missing or incomplete — installing them"; \
		(cd server && npm install --no-audit --no-fund --no-package-lock --ignore-scripts) && ($(SERVER_DEPS_LOAD)); \
	fi
	@echo "  server deps present"

# The Python suite shells out to `claude-wrapper` for the ported helpers
# (`manager-liveness --state/--json`, `fleet-keeper --fleet-session`, …). CI has no
# installed wrapper, so the suite runs against a binary built from this tree, and
# `CLAUDE_WRAPPER_BIN` points every script at it. Without this a subprocess-based
# reader resolves no binary and the tests read a broken install.
TEST_WRAPPER_BIN ?= $(CURDIR)/.test-bin/claude-wrapper

$(TEST_WRAPPER_BIN): $(shell find . -name '*.go' -not -path './vendor/*' 2>/dev/null)
	@mkdir -p "$(dir $(TEST_WRAPPER_BIN))"
	go build -o "$(TEST_WRAPPER_BIN)" .

# `fleet-board` is the Go binary the manager-cap count spawns. Same seam as `CLAUDE_WRAPPER_BIN`:
# CI has no installed `fleet-board`, so the suite runs against a binary built from this tree and
# `FLEET_BOARD_BIN` points the server at it.
TEST_FLEET_BOARD_BIN ?= $(CURDIR)/.test-bin/fleet-board

$(TEST_FLEET_BOARD_BIN): $(shell find . -name '*.go' -not -path './vendor/*' 2>/dev/null)
	@mkdir -p "$(dir $(TEST_FLEET_BOARD_BIN))"
	go build -o "$(TEST_FLEET_BOARD_BIN)" ./cmd/fleet-board

test: check check-server-deps $(TEST_WRAPPER_BIN) $(TEST_FLEET_BOARD_BIN)
	@rc=0; \
	CLAUDE_WRAPPER_BIN="$(TEST_WRAPPER_BIN)" FLEET_BOARD_BIN="$(TEST_FLEET_BOARD_BIN)" node --test server/*.test.mjs || rc=1; \
	exit $$rc

# `test`, not `check`: `check` only parses, `test` runs the suites — and `test: check`, so
# the parse checks stay implied. CI runs this target, so depending on `check` alone is what
# let a red suite report green: `node --test` had never run in CI. The Python suite is
# gone with the last `scripts/` script (`scripts/tests/` holds fixtures only; `make
# check-py-count` reads 0), so the target runs the server suite alone.
#
# `check-server-deps` installs the server dependencies when they are missing. Only a bare
# `node --test` in a fresh worktree needs `npm install` **inside `server/`** first; without it,
# it dies with `ERR_MODULE_NOT_FOUND: Cannot find package '@anthropic-ai/claude-agent-sdk'`,
# which reads as a broken test rather than a missing install.
#
# ⚠️ **The directory is the part that bites, and the error does not name it.** There is no root
# `package.json` in this repo (only `server/package.json`, lockfile `server/bun.lock`), so a
# root `npm install` *succeeds* while resolving nothing, and the identical error comes back —
# a reader following the wrong directory gets no feedback that they did. `server/package.json`'s
# own `start` script is `bun install --no-summary && node supervisor.mjs`, so `bun install`
# inside `server/` works too.
precommit: check-versions check-changelog check-changelog-size check-cask-install-guard check-hook-health-check check-spawn-mode check-spawn-keys check-spawn-target check-open-hand-run check-worker-target check-recording-step check-bucket-clause check-content-key-formula check-subject-write-scope check-provenance-sentence check-necessity-templates check-inflight-limb check-goal-row-clause check-goal-closure-no-abort check-budget check-py-count check-gate-class-order check-step-when check-round-split check-fleet-screen check-manager-proposal-row check-checkbox-regex-drift check-handback-keys check-handback-reads check-handback-size check-round-gate-exit-code check-round-overlap check-drive-ledger-writes check-drive-audit-budget check-fleet-sweep-budget check-topic-sweep-budget check-topic-loop-no-wakeup check-topic-act-predicate-gate check-save-output check-drive-unverifiable-paste check-drive-nudges-sent check-freeable-tabs-acted check-headless-reap-close check-acting-legs check-own-parks-routing check-takeover-tier test check-wrote-nothing

.PHONY: default hooks version-smoke check-versions check-changelog check-changelog-size check-cask-install-guard check-hook-health-check check-changelog-unreleased-fold changelog-archive check-spawn-mode check-spawn-keys check-spawn-target check-open-hand-run check-worker-target check-recording-step check-bucket-clause check-content-key-formula check-subject-write-scope check-provenance-sentence check-necessity-templates check-inflight-limb check-goal-row-clause check-goal-closure-no-abort check-topic-goal-row-legend check-budget check-py-count update-py-baseline check-gate-class-order check-step-when check-round-split check-fleet-screen check-manager-proposal-row check-checkbox-regex-drift check-handback-keys check-handback-reads check-handback-size check-round-gate-exit-code check-round-overlap check-drive-audit-budget check-fleet-sweep-budget check-topic-sweep-budget check-topic-loop-no-wakeup check-topic-act-predicate-gate check-save-output check-drive-unverifiable-paste check-drive-nudges-sent check-freeable-tabs-acted check-headless-reap-close check-acting-legs check-own-parks-routing check-takeover-tier check-manager-allowlist check check-server-deps test precommit check-wrote-nothing install-close-worker

# ── Go daemon (moved here 2026-12-08; provenance in CHANGELOG) ────────────
#
# The daemon binary and the PreToolUse hook are Go; the plugin surface above is not.
# `test` above is the server suite, so the Go suite is `go-test` here — one name per
# suite, no silent shadowing. `precommit-go` is the Go-side precommit; it is NOT
# folded into `precommit` so a Go toolchain problem cannot block the plugin checks.

SERVICE = bborbe/claude-supervisor
# ⚠️ NOT on PATH, deliberately. `~/.local/bin` sits ahead of /opt/homebrew/bin in
# several environments, so a hand-built copy there silently shadows the Homebrew
# cask — and on 2026-12-13 one did: a stale `~/.local/bin/claude-wrapper` exec'd
# scripts/answer-reach.py after commit 491d0b2ce had deleted it, failed silently,
# and every headless spawn was refused with `reason: answer-path` until the binary
# was removed. `claude-wrapper` is a command the plugin's Stop hooks call BY NAME,
# so the cask must be the one that answers; this target is for a deliberate local
# build, never a shadow.
INSTALL_BIN ?= $(HOME)/.local/libexec/claude-wrapper
CODESIGN_IDENTITY ?= bborbe local codesign

GOIMPORTS_REVISER_VERSION ?= v3.12.6
GOLANGCI_LINT_VERSION ?= v2.14.0

.PHONY: precommit-go tidy format lint go-test build install install-hook run

precommit-go: tidy format lint go-test
	@echo "go: ready to commit"

tidy:
	go mod tidy
	go mod verify

format:
	find . -type f -name '*.go' -not -path './vendor/*' -exec gofmt -w "{}" +
	go run github.com/incu6us/goimports-reviser/v3@$(GOIMPORTS_REVISER_VERSION) \
		-project-name github.com/bborbe/claude-supervisor -format ./...

lint:
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...

# The Go parity specs run the Python reference, and the Python now reaches the ported
# leaf verbs through `claude-wrapper`. Without a built binary those readers resolve a
# stale installed wrapper — or none at all — and the parity comparison grades the
# Python against a binary that is not this tree. Same prerequisite and env as `test`.
go-test: $(TEST_WRAPPER_BIN)
	CLAUDE_WRAPPER_BIN="$(TEST_WRAPPER_BIN)" go test -mod=mod -count=1 ./...

# The session page (frontend/), built into frontend/dist and embedded by assets.go.
# A binary built without it works and answers 503 on `/`.
FRONTEND_DIR ?= frontend
TYGO_VERSION ?= v0.2.21

.PHONY: frontend types check-types test-frontend check-frontend
frontend:
	cd $(FRONTEND_DIR) && npm ci && npm run build

# Generates frontend/src/types.ts from pkg/running_session.go.
types:
	go run github.com/gzuidhof/tygo@$(TYGO_VERSION) generate

check-types: types
	git diff --exit-code $(FRONTEND_DIR)/src/types.ts

test-frontend:
	cd $(FRONTEND_DIR) && npm ci && npm test

check-frontend:
	cd $(FRONTEND_DIR) && npm ci && npm audit --audit-level=high

build: frontend
	go build -o "$(INSTALL_BIN).new" .

# A built binary must answer --version. This is a regression net, NOT the
# quarantine fix: a CI artifact is never quarantined, so it stays green on a
# binary that blocks before `main` on a user's machine — that guard lives in
# .goreleaser.yaml and runs at install time. This one catches a build that
# hangs on its own, which is what a startup deadlock looks like.
VERSION_SMOKE_BIN ?= /tmp/claude-wrapper-version-smoke
version-smoke:
	go build -o "$(VERSION_SMOKE_BIN)" .
	bash scripts/check-version-answers.sh "$(VERSION_SMOKE_BIN)"

# The binary is signed before it is moved into place, so a rebuild never leaves
# an ad-hoc-signed file that TCC treats as a different app on the next start.
.PHONY: install
install: frontend
	@security find-identity -p codesigning | grep -qF '"$(CODESIGN_IDENTITY)"' \
		|| { echo "codesign identity '$(CODESIGN_IDENTITY)' not in keychain" >&2; exit 1; }
	mkdir -p "$(dir $(INSTALL_BIN))"
	go build -o "$(INSTALL_BIN).new" .
	codesign -f -s "$(CODESIGN_IDENTITY)" -i de.bborbe.claude-wrapper "$(INSTALL_BIN).new"
	codesign --verify --strict "$(INSTALL_BIN).new"
	mv -f "$(INSTALL_BIN).new" "$(INSTALL_BIN)"

# install-hook builds cmd/hook, smoke-tests it, and swaps it into
# ~/.claude/hooks/hook — the PreToolUse hook every session runs on every tool call.
# It fails closed (`hook || exit 2`), so the smoke gate runs before the swap and the
# previous binary is kept at ~/.claude/hooks/hook.prev for a one-line rollback.
# DRY_RUN=1 stops after the smoke gate.
# install-close-worker builds cmd/close-worker — the Go close command —
# into ~/.local/bin/close-worker, signed like the daemon.
# The plugin ships scripts, not binaries, so a plugin update never installs this;
# `/supervisor:close` calls the binary and would run the OLD one until this ran.
# ⚠️ KEEP ON PATH. `close-worker` is invoked by bare name, and no cask provides it,
# so moving it off PATH would break `/supervisor:close`. Unlike `claude-wrapper`
# above it shadows nothing — there is no cask to shadow — which is why only
# INSTALL_BIN moved.
CLOSE_WORKER_BIN ?= $(HOME)/.local/bin/close-worker

.PHONY: install-close-worker
install-close-worker:
	@security find-identity -p codesigning | grep -qF '"$(CODESIGN_IDENTITY)"' \
		|| { echo "codesign identity '$(CODESIGN_IDENTITY)' not in keychain" >&2; exit 1; }
	mkdir -p "$(dir $(CLOSE_WORKER_BIN))"
	go build -o "$(CLOSE_WORKER_BIN).new" ./cmd/close-worker
	codesign -f -s "$(CODESIGN_IDENTITY)" -i de.bborbe.close-worker "$(CLOSE_WORKER_BIN).new"
	codesign --verify --strict "$(CLOSE_WORKER_BIN).new"
	mv -f "$(CLOSE_WORKER_BIN).new" "$(CLOSE_WORKER_BIN)"

# install-fleet-board builds cmd/fleet-board — the Go replacement for
# scripts/fleet-board.py — into ~/.local/bin/fleet-board, signed like the daemon.
# The plugin ships scripts, not binaries, so a plugin update never installs this; a
# re-pointed caller would run the OLD binary until this ran. That is why the callers
# move in a separate change: this target is what gives them something to call.
FLEET_BOARD_BIN ?= $(HOME)/.local/bin/fleet-board

.PHONY: install-fleet-board
install-fleet-board:
	@security find-identity -p codesigning | grep -qF '"$(CODESIGN_IDENTITY)"' \
		|| { echo "codesign identity '$(CODESIGN_IDENTITY)' not in keychain" >&2; exit 1; }
	mkdir -p "$(dir $(FLEET_BOARD_BIN))"
	go build -o "$(FLEET_BOARD_BIN).new" ./cmd/fleet-board
	codesign -f -s "$(CODESIGN_IDENTITY)" -i de.bborbe.fleet-board "$(FLEET_BOARD_BIN).new"
	codesign --verify --strict "$(FLEET_BOARD_BIN).new"
	mv -f "$(FLEET_BOARD_BIN).new" "$(FLEET_BOARD_BIN)"
# install-park-event builds cmd/park-event — the Go replacement for
# scripts/park-event.py — into ~/.local/bin/park-event, signed like the daemon.
# The plugin's command files (`commands/defer.md`, `commands/worker-drive.md`) call
# this binary, and a plugin update ships scripts, not binaries — so without this
# they keep calling the Python until it runs.
# ⚠️ KEEP ON PATH. Both of those command files invoke `park-event` BY BARE NAME,
# and no cask provides it, so moving it off PATH breaks `/vault-cli:defer` and
# `/supervisor:worker-drive`. It shadows nothing — there is no cask to shadow.
PARK_EVENT_BIN ?= $(HOME)/.local/bin/park-event

.PHONY: install-park-event
install-park-event:
	@security find-identity -p codesigning | grep -qF '"$(CODESIGN_IDENTITY)"' \
		|| { echo "codesign identity '$(CODESIGN_IDENTITY)' not in keychain" >&2; exit 1; }
	mkdir -p "$(dir $(PARK_EVENT_BIN))"
	go build -o "$(PARK_EVENT_BIN).new" ./cmd/park-event
	codesign -f -s "$(CODESIGN_IDENTITY)" -i de.bborbe.park-event "$(PARK_EVENT_BIN).new"
	codesign --verify --strict "$(PARK_EVENT_BIN).new"
	mv -f "$(PARK_EVENT_BIN).new" "$(PARK_EVENT_BIN)"

.PHONY: install-hook
install-hook:
	./scripts/install-hook.sh

.PHONY: run
run:
	go run -mod=mod . -listen "localhost:$(CLAUDE_WRAPPER_PORT)" -claude-bin claude

# ── Release ─────────────────────────────────────────────────────────────
#
# Releases build in CI, not on this Mac. `.github/workflows/release.yml` runs
# goreleaser on `release: published`, attaches the assets to the Release the
# watcher cut, and pushes the Homebrew cask.
#
# No signing key is stored in the repo's secrets — it is public, and the operator's
# rule (2026-12-13, card d17454b3) is that the identity never leaves the login
# keychain. So CI ships ad-hoc-signed Darwin binaries and the cask signs the
# INSTALLED binary on this Mac (`homebrew_casks[0].hooks.post.install_steps`), which
# is what keeps the Full Disk Access grant pinned across an upgrade.
#
#   make release         FALLBACK: attach assets to an already-published Release by hand
#   make release-check   build every target with --snapshot, publish nothing

.PHONY: release-check
release-check:
	./scripts/release.sh --snapshot

.PHONY: release
release:
	./scripts/release.sh
