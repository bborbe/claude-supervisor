// Every environment read the server makes — and the user's config file — in one place.
//
// Scattered `process.env` access makes a service's real configuration surface
// impossible to enumerate and defeats fail-fast validation — a typo in a rarely-hit
// path fails at runtime rather than at boot. The Node service guide states this as a
// MUST (RULE node/config/env-read-at-boundary), and the review of the liveness guard
// caught `liveness.mjs` reading two vars at module level: a library module, not a
// bootstrap, so squarely in scope.
//
// Fixing only those two would have missed the point. The rule's rationale is that the
// surface be *enumerable*, and two of thirteen is not — the other eleven sat in the
// entrypoint, which the rule exempts but which was hiding the same surface. So this
// owns all of them, entrypoint included, and `config.test.mjs` fails the build if any
// other module reads `process.env` again.
//
// Values are resolved once at load and frozen; nothing downstream reads the
// environment a second time, so tests inject values instead of depending on ambient
// process state. The same holds for the config file read below: resolved once, which is
// why editing it takes effect on the next server start rather than the next spawn.

import { readFileSync } from 'node:fs'
import { homedir } from 'node:os'
import { join, resolve } from 'node:path'

const ENV = process.env

const CONFIG_HOME = ENV.XDG_CONFIG_HOME || join(homedir(), '.config')
const STATE_HOME = ENV.XDG_STATE_HOME || join(homedir(), '.local', 'state')
// Claude Code's config home — the session registry and the transcript root the whole fleet
// reads. Read from the SUPERVISOR's own variable, never from the ambient `CLAUDE_CONFIG_DIR`.
//
// ⚠️ `CLAUDE_CONFIG_DIR` belongs to the `claude` CLI. A server that honours it inherits
// whatever its parent happened to carry, and the failure is silent in both directions.
// Measured 2026-10-09: `cc-private` handed `CLAUDE_CONFIG_DIR=~/.claude-verify` (the
// openbrain scenario test dir) to the server, which resolved its registry and transcript
// root there — so `spawn_agent` reported a `transcript_dir` no fleet reader can see and
// found no session registration, leaving every worker it spawned invisible to
// attention-controller, `list_agents` and Vault UI. Nothing errored; the server ran and
// reported success while the fleet saw nothing, which is the same defect class as an empty
// attention feed — indistinguishable from a calm fleet.
//
// So an inherited value that DISAGREES with the resolved home is a refusal, not a fallback.
// The healthy case is the pinned one: the `cc-*` launchers export
// `CLAUDE_CONFIG_DIR="$HOME/.claude"` (bborbe/scripts `69d41cc`), which equals the default
// and therefore does not refuse. `SUPERVISOR_CLAUDE_CONFIG_DIR` is the deliberate opt-in for
// pointing the server at a different home — the inherited variable is never that signal.
const DECLARED_CONFIG_DIR = ENV.SUPERVISOR_CLAUDE_CONFIG_DIR || null
const CLAUDE_HOME = DECLARED_CONFIG_DIR || join(homedir(), '.claude')

// Compared after `resolve`, so a trailing slash or a `..` segment is the same home rather
// than a spurious refusal — a guard that fires on spelling is one the operator learns to
// ignore.
const samePath = (a, b) => resolve(a) === resolve(b)

const INHERITED_CONFIG_DIR = ENV.CLAUDE_CONFIG_DIR || null

// Null is the normal case and the only one the server proceeds on. The message names the
// variable, both paths, and the opt-in: a refusal that does not say where to fix it sends
// the operator to edit a file that is not the cause.
// ⚠️ `!DECLARED_CONFIG_DIR` is the first clause, and it is what makes the opt-in an escape
// hatch rather than a second way to trip the guard. Once the operator has said where this
// server's home is, the ambient variable is simply not this server's business — refusing
// then would block a deliberately-configured server over noise, and would answer an explicit
// declaration by telling the operator to declare something else.
const CLAUDE_HOME_REFUSAL =
  !DECLARED_CONFIG_DIR && INHERITED_CONFIG_DIR && !samePath(INHERITED_CONFIG_DIR, CLAUDE_HOME)
    ? `refusing to start: CLAUDE_CONFIG_DIR is ${INHERITED_CONFIG_DIR}, which is not this ` +
      `server's Claude home (${CLAUDE_HOME}). This server was started from a parent whose ` +
      `Claude config dir differs, so its session registry and transcript root would be read ` +
      `from the wrong place — spawns would report a transcript_dir no fleet reader can see ` +
      `and register nowhere the fleet looks. Fix the parent (the cc-* launchers pin this to ` +
      `$HOME/.claude), or set SUPERVISOR_CLAUDE_CONFIG_DIR=${INHERITED_CONFIG_DIR} to declare ` +
      `that home deliberately.`
    : null

const CONFIG_DIR = join(CONFIG_HOME, 'claude-supervisor')
const STATE_DIR = join(STATE_HOME, 'claude-supervisor')

// Where the operator-local attention hook keeps its per-session state. Read here rather than
// in `answer-marker.mjs` because this repo keeps the whole configuration surface enumerable
// in one place — a module reading `process.env` directly is a surface nothing can list, and
// `config.test.mjs` fails the build on it.
//
// ⚠️ The default is NOT under STATE_DIR: the reader is `~/.claude/hooks/attention-log.py`,
// which resolves `ATTENTION_STATE_DIR` or `~/.claude/state/attention`. A writer pointed
// anywhere else is a silent no-op on both sides — the marker lands and no hook ever reads it.
const ATTENTION_STATE_DIR = ENV.ATTENTION_STATE_DIR || join(homedir(), '.claude', 'state', 'attention')

// `off` is a value, not an absence: an unset var means "use the default path", while
// `off` means "no file log at all". Reading them as one thing turns off into default.
const PERMISSION_LOG =
  ENV.SUPERVISOR_PERMISSION_LOG === 'off'
    ? null
    : ENV.SUPERVISOR_PERMISSION_LOG || join(STATE_DIR, 'permissions.jsonl')

// The SDK prices a turn from Anthropic's list, so the figure is only the truth when the
// traffic actually goes there. Under claude-code-router it goes to whatever backend the
// router points at, and the number becomes fiction — measured 2026-09-13 at $0.40–$0.79
// per worker against vLLM. The env var is the whole signal: unset means the SDK reaches
// Anthropic itself, set means something else is on the other end.
const ANTHROPIC_BASE_URL = ENV.ANTHROPIC_BASE_URL || null
const COST_FIGURES_MEANINGFUL =
  !ANTHROPIC_BASE_URL || ANTHROPIC_BASE_URL.includes('api.anthropic.com')

// The user's config file, read here for the same reason every env var is: so the whole
// configuration surface is enumerable in one place and resolved once at boot rather than
// re-read in a hot path. Absent is the normal case — most users have none and take the
// built-in default — so ENOENT is silence, while a file that EXISTS and cannot be parsed
// is reported, because that is a file the operator wrote and believes is in effect.
//
// Kept raw and unvalidated: which keys mean what, and which values are legal, belongs to
// spawn-mode.mjs, where it can be unit-tested without touching a filesystem.
const CONFIG_FILE = ENV.SUPERVISOR_CONFIG || join(CONFIG_DIR, 'config.json')

export const readConfigFile = (path) => {
  let raw
  try {
    raw = readFileSync(path, 'utf8')
  } catch (error) {
    return error.code === 'ENOENT' ? { file: null, error: null } : { file: null, error: `cannot read ${path}: ${error.message}` }
  }
  try {
    return { file: JSON.parse(raw), error: null }
  } catch (error) {
    return { file: null, error: `${path} is not valid JSON: ${error.message}` }
  }
}

const CONFIG_FILE_READ = readConfigFile(CONFIG_FILE)

// Every `<PREFIX><NAME>` environment variable, as `{ <name>: value }` — the A2A per-target maps.
//
// ⚠️ The name is lowercased with `_` → `-`, because the operator's cluster names are
// lowercase-hyphen (`octopus-dev`) and an environment variable cannot carry a hyphen. That makes
// the mapping lossy — `OCTOPUS_DEV` and `OCTOPUS-DEV` are the same key — which is why the config
// FILE is documented as the preferred source and this route is documented as the normalized one.
//
// Empty and whitespace-only values are dropped rather than kept: an unset target must read as
// "not configured" so the resolver refuses, and a blank string would otherwise pass `set`'s
// `!== ''` test only to fail the URL check with a message about a value the operator never meant
// to set.
function collectPrefixed(env, prefix) {
  const out = {}
  for (const [name, value] of Object.entries(env)) {
    if (!name.startsWith(prefix)) continue
    if (typeof value !== 'string' || value.trim() === '') continue
    const suffix = name.slice(prefix.length)
    if (suffix === '') continue
    out[suffix.toLowerCase().replace(/_/g, '-')] = value
  }
  return out
}

const LOOPBACK = new Set(['localhost', '127.0.0.1', '::1', '[::1]'])

// A dotted-quad in 127/8. WHATWG normalisation collapses the decimal and hex spellings
// (`2130706433`, `0x7f000001`, `127.1`) onto `127.0.0.1` before `url.hostname` is read, so
// this only ever sees dotted-decimal.
//
// ⚠️ The octet range check is DEFENCE IN DEPTH, not the live guard: Node's URL parser rejects
// an out-of-range octet outright (`new URL('http://127.0.0.256:1')` throws ERR_INVALID_URL),
// so such an input is refused by the `catch` above and never reaches this function. The check
// stays because a parser that instead fell back to domain parsing would hand `127.0.0.256`
// here as an opaque host, and then only this line would stop it. Exported so the check is
// exercised directly rather than only through a path that cannot reach it.
export function isLoopbackV4(host) {
  const m = /^127\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(host)
  return m !== null && [m[1], m[2], m[3]].every((o) => Number(o) <= 255)
}

// Resolve the wrapper origin, refusing anything that is not loopback.
//
// The wrapper's API is unauthenticated by design — it is a local control plane — and a spawn
// sends it the whole inherited environment, credentials included. So the one thing that must
// not be configurable is pointing it off this machine.
//
// ⚠️ A bad value is RETURNED as a refusal, not thrown. This module's contract is that
// refusals are surfaced so the whole surface stays enumerable and testable, with
// `supervisor.mjs` acting on them at boot — the same shape `claudeHomeRefusal` uses. Throwing
// here would make `config.mjs` unimportable, so one mistyped environment variable would take
// down tab workers, the attention surface and everything else at load, in a deployment that
// may never spawn a wrapper-backed worker at all.
export function resolveWrapperUrl(raw) {
  const fallback = 'http://localhost:18090'
  const value = typeof raw === 'string' && raw.trim() !== '' ? raw.trim() : fallback
  let url
  try {
    url = new URL(value)
  } catch {
    // ⚠️ Never echo the raw value: a malformed URL can carry userinfo, and this string reaches
    // the spawn reply and the log.
    return { url: fallback, refusal: 'SUPERVISOR_WRAPPER_URL is not a URL' }
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    return { url: fallback, refusal: `SUPERVISOR_WRAPPER_URL must be http(s), got ${url.protocol}` }
  }
  if (!LOOPBACK.has(url.hostname) && !isLoopbackV4(url.hostname)) {
    return {
      url: fallback,
      refusal:
        `SUPERVISOR_WRAPPER_URL must point at loopback: the wrapper API is unauthenticated ` +
        `and a spawn sends the inherited environment to it. Got host ${url.hostname}`,
    }
  }
  // ⚠️ The ORIGIN, not the trimmed string. A value carrying a path, query or fragment
  // (`http://localhost:18090/base`) passed the host check and was then returned verbatim, so
  // `baseOf()` concatenated `/base/api/1.0/...` and every wrapper call silently 404'd. The
  // origin is the only thing the comment above claims to enforce, and `url.origin` also drops
  // any userinfo, which is what kept a credential out of the reply and the log.
  return { url: url.origin, refusal: null }
}

const wrapperResolution = resolveWrapperUrl(ENV.SUPERVISOR_WRAPPER_URL)

export const config = Object.freeze({
  // stderr is the transport-safe log channel — stdout carries MCP frames — so a file
  // log is opt-in and nothing depends on a machine-local path by default.
  logFile: ENV.SUPERVISOR_LOG || null,

  // User-editable files live under XDG paths, never inside this checkout: a config you
  // edit must not dirty a git tree, and `git pull` must not be able to clobber it.
  configDir: CONFIG_DIR,
  stateDir: STATE_DIR,
  // Where the operator-local attention hook reads its per-session markers. Distinct from
  // `stateDir` on purpose — see the resolution above.
  attentionStateDir: ATTENTION_STATE_DIR,
  claudeHome: CLAUDE_HOME,

  // Non-null means this server must NOT start — see the resolution above for the defect it
  // prevents. Surfaced rather than thrown here so the whole surface stays enumerable and
  // testable; `supervisor.mjs` is what acts on it, at boot.
  claudeHomeRefusal: CLAUDE_HOME_REFUSAL,

  userPolicy: ENV.SUPERVISOR_POLICY || join(CONFIG_DIR, 'policy.json'),
  permissionLog: PERMISSION_LOG,
  // The binary the permission-tier wrapper spawns. `CLAUDE_WRAPPER_BIN` is what the Makefile
  // sets for the suite; production resolves `claude-wrapper` from PATH. Read here, not in
  // `permission-tier.mjs`, so the whole configuration surface stays enumerable.
  permissionTierCommand: ENV.CLAUDE_WRAPPER_BIN || 'claude-wrapper',
  // The binary the drill server's answer-path probe spawns. Same resolution as
  // `permissionTierCommand`, read here for the same reason: the whole configuration
  // surface stays enumerable, and no other module reads the environment.
  answerPathCommand: ENV.CLAUDE_WRAPPER_BIN || 'claude-wrapper',
  // The binary the cluster heartbeat reader spawns. Same resolution as `permissionTierCommand`
  // and `answerPathCommand`, read here for the same reason: the whole configuration surface
  // stays enumerable, and no other module reads the environment.
  clusterHeartbeatCommand: ENV.CLAUDE_WRAPPER_BIN || 'claude-wrapper',
  // The binary the manager-cap count spawns (`cmd/fleet-board`, installed by
  // `make install-fleet-board` at its `FLEET_BOARD_BIN` target). `FLEET_BOARD_BIN` is what
  // the Makefile sets for the suite; production resolves `fleet-board` from PATH. Read here,
  // not in `manager-sessions.mjs`, so the whole configuration surface stays enumerable.
  fleetBoardCommand: ENV.FLEET_BOARD_BIN || 'fleet-board',

  // Where the spawn default comes from. Three fields rather than one resolved answer:
  // the PATH is what a refusal message has to name so the operator knows which file to
  // edit, the parsed FILE and the env var are the two sources whose precedence is
  // decided per spawn in spawn-mode.mjs, and the read ERROR is surfaced by the server's
  // own logger rather than swallowed here.
  configFile: CONFIG_FILE,
  configFileContents: CONFIG_FILE_READ.file,
  configFileError: CONFIG_FILE_READ.error,

  // The A2A status callback a CLUSTER worker is told to POST to. A pod reaches neither this
  // machine's Docker gateway name (CoreDNS has no such name) nor its LAN address (the worker's
  // generated egress policy permits only in-cluster namespaces), so the only route out is a
  // relay the operator deploys inside `agent` — already permitted — and names here. Both are
  // raw and unvalidated like the fields below: `null` means "no relay exists", which leaves a
  // cluster spawn on the Docker-gateway default rather than inventing an address.
  a2aPushPort: ENV.SUPERVISOR_A2A_PUSH_PORT || null,
  // ⚠️ LOOPBACK BY DEFAULT, AND WIDENING IT IS A DELIBERATE ACT. The receiver is
  // token-authenticated, but a loopback bind is still the narrowest surface that works — the
  // docker path needs nothing wider. A relay on another host cannot reach loopback, so the
  // operator sets this to the address that host can dial; that is the only reason to.
  a2aPushHost: ENV.SUPERVISOR_A2A_PUSH_HOST || null,
  // The push router that owns the stable address a cluster relay forwards to. Set, this
  // session keeps its receiver on loopback and registers its token there; unset, it binds
  // whatever `a2aPushHost` / `a2aPushPort` say, which a fixed port admits for one process only.
  a2aPushRouterUrl: ENV.SUPERVISOR_A2A_PUSH_ROUTER_URL || null,
  a2aK8sCallbackUrl: ENV.SUPERVISOR_A2A_K8S_CALLBACK_URL || null,

  // Raw and deliberately unvalidated, exactly like permissionMode below: the legal
  // values and the message naming a bad one belong to the module that owns the meaning.
  spawnMode: ENV.SUPERVISOR_SPAWN_MODE || null,
  // Unset means unlimited, which is the shipped state — see resolveMaxConcurrent.
  maxConcurrent: ENV.SUPERVISOR_MAX_CONCURRENT || null,
  // The HARD ceiling above the soft cap above. Unlike `maxConcurrent`, unset here resolves
  // to DEFAULT_MAX_CONCURRENT_HARD rather than to unlimited — the ceiling is always in
  // force unless the soft key's `0` switches the pair off. See resolveMaxConcurrent.
  maxConcurrentHard: ENV.SUPERVISOR_MAX_CONCURRENT_HARD || null,
  // How fast sessions may be OPENED — an arrival bound, not a population bound, and so a
  // different question from the two caps above (see start-rate.mjs). Raw and unvalidated,
  // like its siblings: the legal values and the refusal message belong to the module that
  // owns the meaning.
  maxStartsPerMinute: ENV.SUPERVISOR_MAX_STARTS_PER_MINUTE || null,

  // Where the cluster's `claude-interactive` service is reachable from THIS machine — the
  // address a cluster spawn POSTs a prompt to. Raw and unvalidated, like the two above: the
  // legal shape and the refusal message belong to cluster-spawn.mjs, which can be tested
  // without a filesystem or an environment.
  //
  // ⚠️ Unset means "the cluster target is not configured here", and a cluster spawn then
  // REFUSES rather than reaching for a default. That is not defensiveness: the pod publishes
  // no Service of its own, the supervisor runs on a different machine from the pod, and the
  // operator's cluster rules forbid a port-forward — so there is no address to guess, and a
  // guessed one (a `localhost:9090` default is the obvious candidate) fails against the
  // operator's own machine while reading like a cluster problem.
  clusterUrl: ENV.SUPERVISOR_CLUSTER_URL || null,

  // The bearer token a cluster spawn presents to that same service. Read here for the same
  // reason as every other value: this module owns the environment surface (see the header),
  // which is what keeps cluster-spawn.mjs a pure function taking the token as an argument.
  //
  // ⚠️ The NAME is the counterparty's, not ours. `INTERACTIVE_AUTH_TOKEN` is what the service
  // itself reads at startup (`bborbe/agent` `docs/interactive-service.md` § Authentication),
  // so one variable configures both halves. A `SUPERVISOR_`-prefixed alias would be a second
  // name for one secret, which is how the two ends drift apart while both look configured.
  //
  // ⚠️ Unset means "no token configured here", and a cluster spawn then REFUSES — see
  // resolveAuthToken in cluster-spawn.mjs. Omitting the header is not a neutral fallback: the
  // service answers 401 before the route's handler runs, so an unconfigured supervisor would
  // fail as an authorization error naming nothing the operator can act on.
  //
  // Raw and deliberately unvalidated, like clusterUrl above: the legal shape and the refusal
  // message belong to cluster-spawn.mjs, which can be tested without an environment.
  clusterAuthToken: ENV.INTERACTIVE_AUTH_TOKEN || null,

  // The A2A worker-controller's base URL and the token this server presents to it — one entry
  // per TARGET, where a target is `docker` or `k8s:<cluster>` (2026-10-20).
  //
  // ⚠️ TWO names of OUR OWN, unlike the cluster pair above, and the asymmetry is deliberate. The
  // cluster token reuses `INTERACTIVE_AUTH_TOKEN` because that is the name the SERVICE reads at
  // startup, so one variable configures both halves. The controller mints a PER-WORKER token for
  // each turn and its own control token is a separate secret with no counterparty name to borrow,
  // so these are the supervisor's own keys and appear under `a2a` in the config file.
  //
  // ⚠️ PER TARGET, and there is deliberately no target-agnostic variable. The controller runs on
  // this Mac for `docker` and once per cluster for `k8s` — separate deployments, separate control
  // secrets, and no address or token that is right for more than one. A single `SUPERVISOR_A2A_URL`
  // is not a default; it is a value that is wrong for every target but one (measured 2026-10-14: a
  // `target: "docker"` spawn against the one configured URL created a k8s pod).
  //
  // The file carries the same split, as a target-keyed map under `a2a.url`; the environment wins.
  //
  // ⚠️ THE ENVIRONMENT IS SCANNED, not enumerated, because the cluster set is the operator's and
  // grows without a code change. `SUPERVISOR_A2A_URL_<SUFFIX>` becomes the key `suffix.toLowerCase()
  // with '_' → '-'`, so `…_OCTOPUS_DEV` is the cluster `octopus-dev`. That mapping is lossy
  // (`octopus_dev` and `octopus-dev` collide) and it is the ONLY lossy one on this path: the file
  // map is keyed by the cluster name as written, which is why the file is the preferred source.
  // `docker` and `k8s` are reserved: a target KIND and the legacy default-cluster alias, never a
  // cluster name.
  //
  // Unset means "that target is not configured here", and such a spawn REFUSES rather than
  // reaching for a default — see `resolveA2AControllerTarget`, which owns both the shape rules
  // and the refusals so they can be tested without an environment.
  //
  // ⚠️ Neither token is ever logged, echoed or written. Nothing in this module prints them, and
  // the record that holds one is an allowlisted projection away from every read surface.
  a2aUrls: collectPrefixed(ENV, 'SUPERVISOR_A2A_URL_'),
  a2aTokens: collectPrefixed(ENV, 'SUPERVISOR_A2A_TOKEN_'),
  // The cluster a bare `k8s` target resolves to. Unset means the built-in default (`nukedev`,
  // what the single `k8s` target meant before clusters existed), so a live row keeps working
  // with no config edit. The FILE's `a2a.defaultCluster` is read by the resolver, which owns
  // that precedence; this is only the environment's contribution.
  a2aDefaultCluster: ENV.SUPERVISOR_A2A_DEFAULT_CLUSTER || null,

  // Whether a reported cost figure describes the traffic that actually ran. See the
  // note above the resolution — this is a property of the deployment, not of a turn.
  anthropicBaseUrl: ANTHROPIC_BASE_URL,
  costFiguresMeaningful: COST_FIGURES_MEANINGFUL,

  // Claude Code's live session registry, keyed by pid. Read-only, and the only probe
  // that sees a session whose id appears in no process's command line.
  sessionsDir: ENV.SUPERVISOR_SESSIONS_DIR || join(CLAUDE_HOME, 'sessions'),

  // Where Claude Code writes session transcripts, as `<projectsDir>/<escaped-cwd>/<id>.jsonl`.
  // Only the ROOT is configuration: the per-session directory is escaped from a cwd, and
  // deriving it back from a cwd is the unreliability tab-read.mjs exists to avoid. A
  // reader that needs a transcript resolves it by session id against this root instead.
  projectsDir: ENV.SUPERVISOR_PROJECTS_DIR || join(CLAUDE_HOME, 'projects'),

  // The role → {chip, window_id} map the WezTerm config publishes on its reconcile tick.
  // Only the PATH lives here, and unlike every other file in this module it is re-read on
  // each spawn rather than resolved once at boot: the map is republished whenever a
  // purpose window is adopted, so a boot-time copy would pin a stale window id for the
  // life of the server — the exact staleness the map exists to avoid.
  roleMap: ENV.SUPERVISOR_ROLE_MAP || join(homedir(), '.cache', 'wezterm-role-map.json'),

  // ⚠️ There is deliberately NO ledger-directory field here any more, and its absence is the
  // change rather than an omission. The durable spawn ledger is attention-controller's
  // session-ledger store, reached over HTTP at `attentionStoreUrl` — every reader moved onto it,
  // and the file write that used to sit beside this config went with the last of them. The
  // variable that named that directory is retired rather than repurposed: one that still named a
  // path no code reads is how an operator points a store at the wrong place and reads the silence
  // as an empty fleet.
  //
  // ⚠️ Neither the retired path nor the retired variable is spelled here, and that is deliberate:
  // SC2 of the task that retired the store asserts each accessor with a pinned per-file probe
  // matching those two literals, so naming them in a comment would fail the probe on a file whose
  // code is already clean. Both are named in `docs/fleet-surface.md`, where an operator looks.

  // The headless-worker heartbeat store: one transient file per live worker, whose mtime is
  // refreshed by the server that owns it and read by any process that must decide whether
  // that worker is still being worked. A SIBLING of the ledger above, never a field inside
  // it — the ledger is append-only, and stamping liveness into it would make an append-only
  // log a live-state source. Same XDG state home, deliberately: both describe this server's
  // workers, and an operator moving the state dir must not have to find a second name.
  heartbeatDir: ENV.SUPERVISOR_HEARTBEAT_DIR || join(STATE_DIR, 'live'),

  // Where the STATE hooks leave what the session is doing, for the heartbeat timer to read.
  //
  // ⚠️ A SIBLING of `heartbeatDir`, never a file inside it. Everything in that directory is a
  // heartbeat STAMP — keyed by session id and read for its age — so a state file living there
  // would be listed as a session, and a state file whose id matched nothing would be a phantom
  // reading Live. The two are written by different processes at different rates: the hooks
  // write on events, the timer stamps every 30 s.
  heartbeatStateDir: ENV.SUPERVISOR_HEARTBEAT_STATE_DIR || join(STATE_DIR, 'heartbeat-state'),

  // Where a session's ANSWER-REACH records live: proof that this session's answering commands
  // actually reached their routes, which `claude-wrapper answer-path-check` reads instead of
  // trusting an armed loop. A SIBLING of the two above, for the same reason — a reach is not a
  // heartbeat (no timer refreshes it) and not a permission decision (nothing was decided), so
  // folding it into either store would make one reader misread the other's rows.
  // ⚠️ `SUPERVISOR_ANSWER_REACH_DIR` is also the fixture knob the probe's own controls set,
  // exactly as `SUPERVISOR_WORKER_MANAGER_DIR` is for the registration.
  reachDir: ENV.SUPERVISOR_ANSWER_REACH_DIR || join(STATE_DIR, 'answer-reach'),

  // This server's OWN session id — the one Claude Code started it under. Used to stamp a
  // heartbeat for the session the server is running inside, which the per-worker stamps
  // above cannot cover: they are keyed on workers this server spawned, and an interactive
  // tab is not one of those.
  //
  // ⚠️ `null` rather than a guess when the variable is absent. A server started outside a
  // session has no id, and stamping under an invented one would put a row in the shared
  // store that no session can ever clear — a permanent phantom reading Live until its TTL.
  // The caller treats `null` as "no self-stamp", which is the honest answer.
  sessionId: ENV.CLAUDE_CODE_SESSION_ID || null,

  // The mode the SERVER THAT SPAWNED THIS SESSION declared for it — `headless`, `interactive`,
  // or absent when no server spawned it (the operator's own session, a session opened by hand,
  // a path-B resume that goes through no server).
  //
  // ⚠️ Read here rather than in `heartbeat.mjs`, which owns the stamp and must not consult
  // ambient process state: this module owns the server's whole environment surface, so a second
  // reader of `process.env` is what `config.test.mjs` fails the build on.
  //
  // ⚠️ The value is the spawn's OWN handover (`workerEnvFor` in `spawn-mode.mjs` sets
  // `SUPERVISOR_WORKER_MODE` on both the SDK and the tab path), inherited by this server because
  // the worker's session starts it. So a server running inside a headless worker knows that fact
  // locally — no ledger, no registry and no store read, none of which may sit on the liveness
  // path. `heartbeat.mjs` uses it to decide whether this server stamps the session at all; see
  // `selfStampRefusal` there for the defect that makes it stand down.
  workerMode: ENV.SUPERVISOR_WORKER_MODE || null,

  // Raw and deliberately unvalidated here: the allowed-mode list and the warning that
  // names a bad value both belong to the server's own logger, not to this module.
  permissionMode: ENV.SUPERVISOR_PERMISSION_MODE || null,

  // The attention store this server reads `permission` answers from — the delivery half of
  // the arm in `scripts/attention-answer.py`, which writes them.
  //
  // Two env names, deliberately, and they mean ONE thing rather than two: the arm reads
  // `ATTENTION_STORE_URL`, so an operator who moves the store must not have to discover a
  // second name for the same address — a server polling the old URL would log a connection
  // error every two seconds while the arm wrote happily to the new one.
  //
  // `off` is a value, not an absence, following permissionLog above: unset takes the
  // default, while `off` stops the loop entirely. That is what a deployment with no
  // attention stack wants, rather than a poll that fails forever.
  attentionStoreUrl:
    ENV.SUPERVISOR_ATTENTION_STORE === 'off'
      ? null
      : ENV.SUPERVISOR_ATTENTION_STORE || ENV.ATTENTION_STORE_URL || 'http://localhost:18080',

  claudeCmd: ENV.SUPERVISOR_CLAUDE_CMD || null,
  mcpConfig: ENV.SUPERVISOR_MCP_CONFIG || null,

  // Where claude-wrapper listens. The headless spawn path starts its children THERE rather
  // than in this process, because a permission park belongs to whoever holds the child's
  // stdin — and a park held here is answerable only by this server, then dies with it.
  // Same default as the wrapper's own `--listen`, so an unconfigured machine works.
  //
  // ⚠️ LOOPBACK ONLY, and the check is not decoration. A spawn sends the whole inherited
  // environment — `baseEnv` below, including `ANTHROPIC_BASE_URL` and any credential riding
  // in it — to this URL in cleartext, on every spawn; and no wrapper call sends an auth
  // header. A non-loopback value therefore turns the spawn/message/answer control plane into
  // an unauthenticated endpoint that receives the fleet's credentials.
  wrapperUrl: wrapperResolution.url,
  // Non-null when SUPERVISOR_WRAPPER_URL was refused. `wrapperUrl` then holds the loopback
  // default, so nothing silently points elsewhere; `supervisor.mjs` refuses the spawn and
  // says why. Same shape as `claudeHomeRefusal`.
  wrapperUrlRefusal: wrapperResolution.refusal,

  // The process environment, handed wholesale to a spawned worker so it inherits the
  // launcher's env — PATH, HOME and ANTHROPIC_BASE_URL among it. Here rather than read at
  // the spawn site because this module owns every environment read (see the header), and
  // because the SDK's query `env` option REPLACES the subprocess environment instead of
  // merging with it: a worker built from a hand-picked subset would silently lose whatever
  // this module did not think to name, and losing ANTHROPIC_BASE_URL stops it routing
  // through the router while looking like nothing at all.
  //
  // The whole environment rather than a resolved subset is deliberate. Every other key
  // here is a value this module interprets; this one is the ambient environment being
  // passed through, so the live reference is the honest one — a boot-time snapshot would
  // only be a copy of the same thing.
  baseEnv: ENV,

  // An explicit override, and ONLY that — there is deliberately no built-in colour here.
  // The colour is a role signal, so a hardcoded default IS the defect: `?? '/color pink'`
  // painted every spawn the agent colour, which is how a manager came up indistinguishable
  // from a worker (2026-09-20). The role map supplies it now, resolving an absent `role:`
  // to agent. Unset therefore means "no override", and a spawn whose role did not resolve
  // gets no colour rather than a wrong one — a degradation the caller reports.
  workerColor: ENV.SUPERVISOR_WORKER_COLOR || null,
})
