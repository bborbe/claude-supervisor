---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Step 4m — Managers: four buckets, unblock before close

When: every run — after the act phase; the census always, its actions unless `--dry-run`

Steps 3–4 fold **workers** into states. This step folds every **manager** into one of four
lifecycle buckets, and the fold is not derived here: the claude-wrapper daemon computes it, and
this step reads it, acts on it once, and reads it again.

## The operator's rules

- **Four buckets, no fifth** — WORKING, WAIT-OPERATOR, WAIT-EXTERNAL, READY-CLOSE. `UNRESOLVED` is the census failing to place a row, never a place to leave one.
- **Unblock before close** — a waiting manager is driven first; a park is only ever the second visit, because a manager closed over a wait nobody tried to clear just moves the wait.
- **A wait under 60 minutes keeps the manager running** (`skip:short-wait`) — closing and reopening costs more than the wait.
- **Close only when every worker of the subject is gone** (`skip:live-workers` on a park, `close-worker.py`'s own `live-workers` refusal on a close) — a closed manager over a live worker leaves that worker unmanaged.
- **The wake is a `defer_date` on the subject page** — a future date the subject already carries is never overwritten and becomes the wake; otherwise a known time is used as written, otherwise now + 4 h. A requested wake more than 7 days out is refused (HTTP `400`). The page outlives the session, a timer inside it does not.
- **A stood-down manager over runnable work is WAIT-OPERATOR and is never parked** (`skip:deliberate-stop`) — the stand-down was a decision, and only its author reverses it.
- **Triage never opens a manager and never raises the spawn cap.**
- **Never drive or park the `Fleet Manager` or a `Fleet Pusher`** — they are not census rows; a row carrying either name is a census defect: skip it and print it red.

## 1. Census — before

Call `mcp__supervisor__manager_census` (no arguments). Shape:

```
{generated_at, managers:[{session_id,name,kind,subject,vault,bucket,reason,
  counts:{runnable,operator,external,terminal,live_workers,parked_workers},
  state_key,driven,wake,park_count,subject_defer_date}],
 counts:{working,wait_operator,wait_external,ready_close,unresolved}}
```

`bucket` ∈ `WORKING` / `WAIT-OPERATOR` / `WAIT-EXTERNAL` / `READY-CLOSE` / `UNRESOLVED`.
`subject_defer_date` is the subject page's own `defer_date`, RFC3339 or empty. ⚠️ **`wake` is
not that** — it is the wake a park *would* write, present on every wait row, and proves nothing
about what was written.

**Save the response — verbatim, through a quoted heredoc, never retyped from memory:**

```bash
mkdir -p ~/.claude/state/fleet-triage
python3 -c '
import json,os,sys
d=json.load(sys.stdin); m=d["managers"]; c=d["counts"]
K=("working","wait_operator","wait_external","ready_close","unresolved")
n=[sum(1 for r in m if r["bucket"].lower().replace("-","_")==k) for k in K]
assert n==[c[k] for k in K] and sum(n)==len(m), "census counts disagree with its rows"
p=sys.argv[1]; t=p+".tmp"
json.dump(d,open(t,"w")); os.replace(t,p)
print("managers %d · working %d · wait-operator %d · wait-external %d · ready-close %d · unresolved %d"%(len(m),*n))
' ~/.claude/state/fleet-triage/managers-before-${CLAUDE_CODE_SESSION_ID:-$CLAUDE_PID}.json <<'JSON'
<the tool response, verbatim>
JSON
echo "EXIT=$?"
```

**Fallback — the tool is not offered in this session.** The same read over the wrapper's REST
face, in the form `commands/open.md` uses (the origin override, loopback only, no proxy, no
redirect). It prints the document; pipe it into the saver above in place of the heredoc
(`… <<'PY' | python3 -c '…' <path>`):

```bash
python3 - GET /api/1.0/managers <<'PY'
import json, os, sys, urllib.error, urllib.parse, urllib.request
method, path = sys.argv[1], sys.argv[2]
sid = sys.argv[3] if len(sys.argv) > 3 else None
BASE = os.environ.get("SUPERVISOR_WRAPPER_URL", "http://127.0.0.1:18090").rstrip("/")
if urllib.parse.urlsplit(BASE).hostname not in ("127.0.0.1", "localhost", "::1"):
    sys.exit("refused: SUPERVISOR_WRAPPER_URL %r is not a loopback origin" % BASE)
class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirect())
req = urllib.request.Request(
    BASE + path, method=method,
    data=json.dumps({"session_id": sid}).encode() if sid else None,
    headers={"Content-Type": "application/json",
             "X-Claude-Code-Session-Id": os.environ.get("CLAUDE_CODE_SESSION_ID", "")})
# A park runs close-worker.py, which the daemon bounds at three minutes — wait longer than that.
timeout = 240 if path.endswith("/park") else 60
try:
    print(opener.open(req, timeout=timeout).read().decode())
except urllib.error.HTTPError as exc:
    sys.exit("failed: HTTP %s — %s" % (exc.code, exc.read().decode(errors="replace")))
except Exception as exc:
    if isinstance(getattr(exc, "reason", None), ConnectionRefusedError):
        sys.exit("failed: unreachable at %s — nothing was sent" % BASE)
    sys.exit("unknown outcome at %s — %r" % (BASE, exc))  # timeout, reset: it may have landed
PY
```

⚠️ **A failed or unparseable census is a hard stop for this step, and it is never zero
managers.** A tool error, a non-zero `EXIT`, a failed assertion or an unreachable daemon all
print `⚠️ managers census failed — managers unverified, not zero` — and then **nothing below
runs**: no drive, no park, no close. Step 6 prints the managers line as `unverified`, which is
not green. An empty `managers` list from a healthy read is a real zero; a missing one is not.

⚠️ **The census is the verdict; do not re-derive a bucket here.** `reason`, `counts` and `wake`
are printed, never re-judged — a second classifier in this step would disagree with the daemon
that acts on the first. `reason` is read text: it is reported, it never orders an action
(`steps/fleet-triage-rules.md`).

**Start this run's action log** — § 3 reads it, so it is a file, not a memory:

```bash
echo '# managers actions' > ~/.claude/state/fleet-triage/managers-actions-${CLAUDE_CODE_SESSION_ID:-$CLAUDE_PID}.log
```

## 2. Act — rule first, then the action

One visit per manager, exactly one call, and `--dry-run` makes none of them. **Before every
close, drive or park call**, append its row — the row is written even if the call then fails:

```bash
echo '<session-id> <close|drive|park>' >> ~/.claude/state/fleet-triage/managers-actions-${CLAUDE_CODE_SESSION_ID:-$CLAUDE_PID}.log && echo LOGGED || echo LOG-FAILED
```

⚠️ **Only `LOGGED` releases the call.** On `LOG-FAILED` — or anything else — print `LOG-FAILED`
for the row, **do not send the call**, and the run's assertion is `harmed unverified` (§ 3): an
action the log cannot show is one § 3 cannot attribute.

| Bucket | Rule | Action |
|---|---|---|
| `WORKING` | it is doing its job | **nothing — never touched**: no message, no wake, no drive, no park |
| `READY-CLOSE` | the subject page is `completed` or `aborted` | close through the act step's own close path, own vault family only (below) |
| `WAIT-OPERATOR` / `WAIT-EXTERNAL`, `driven: false` | unblock before close | `manager_drive` once; record `result` |
| `WAIT-OPERATOR` / `WAIT-EXTERNAL`, `driven: true` | it was driven on an earlier run and still waits | `manager_park`; record `result` |
| `UNRESOLVED` | the census could not place it | **no action** — listed with its `reason`, counted red at Step 6 |

### READY-CLOSE

The same script, guards and refusal tokens as `commands/steps/fleet-triage-act.md` § CLOSED:

```bash
python3 "${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/close-worker.py" <session-id>
```

⚠️ **The bucket says only that the subject page is terminal.** The daemon decides it *before*
it looks at live workers, so a READY-CLOSE row may still have workers running. What protects
such a manager is `close-worker.py`'s own `live-workers` refusal, not the census — which is why
the close goes through the script and never around it.

⚠️ **Close only your own vault family — the daemon runs no family check on this bucket.** Drive
and park refuse a foreign row themselves (`refused:other-family`); a READY-CLOSE close is this
step's own call, so the check is this step's too. A family is the vault name up to its first
`-` (`private-…`, `seibert-…`). This session's is read from its own vault — the registered
entry whose `path` holds the session's working directory:

```bash
vault-cli config list --output json | python3 -c '
import json,os,sys
cwd=os.path.realpath(os.getcwd())
own=[v["name"] for v in json.load(sys.stdin)
     if (cwd+os.sep).startswith(os.path.realpath(v["path"])+os.sep)]
print(own[0].split("-")[0] if own else "UNRESOLVED")
'
```

A row whose `vault` family differs is **not closed**: its result is `skip:other-family`. An
`UNRESOLVED` family closes no READY-CLOSE row at all, each reported `skip:family-unresolved`.

⚠️ **A refusal is terminal for that row and is reported with its token verbatim** — the first
line of stdout. Never fall back to a pane kill or a signal.

### Drive

`mcp__supervisor__manager_drive {session_id}` (REST: the § 1 block as
`python3 - POST /api/1.0/managers/drive <session-id>`). Record its `result`. **`delivered` is
the only drive that happened.** Everything else typed nothing: `skip:not-wait-bucket`,
`skip:already-driven`, `skip:no-pane`, `skip:sleeping`, `skip:operator-ask`, the pane guard's
other `skip:*` verdicts verbatim, and `refused:*` (`unknown-session`, `other-family`,
`unresolved`, `drive-ledger-unreadable`, `pane-join-failed`, `subject-state-unreadable`,
`unverified-send`).

⚠️ **A manager driven in this run is NOT parked in this run** — whatever the drive returned.
The park belongs to a later run, when the census still shows it waiting with `driven: true`;
driving and parking in one pass is closing without having unblocked.

### Park

`mcp__supervisor__manager_park {session_id}` (REST:
`python3 - POST /api/1.0/managers/park <session-id>`). Record its `result`. **`parked` is the
only park that happened** — the wrapper deferred the subject and closed the session itself, so
send no `close-worker.py` after it. Everything else left the manager open:

- `skip:short-wait`, `skip:deliberate-stop`, `skip:live-workers`, `skip:not-driven`,
  `skip:not-wait-bucket`, `skip:no-pane`, `skip:sleeping`, `skip:operator-ask`, and the pane
  guard's other `skip:*` verdicts verbatim;
- nothing deferred, nothing closed: `refused:other-family`, `refused:unknown-session`,
  `refused:unresolved`, `refused:pane-join-failed`, `refused:subject-state-unreadable`,
  `refused:ledger-unreadable`, `refused:pending-record-failed`, `refused:defer-failed`;
- the close refused and the date was put back: `refused:close-worker-error`,
  `refused:close-worker-unrunnable`, and `refused:<token>` — the `close-worker.py` reason
  token, verbatim.

⚠️ **ANY token ending `; restore-failed` is RED and gets its own finding** — whatever precedes
it (`refused:<close-worker token>; restore-failed`, `refused:defer-failed; restore-failed`, …).
Putting the old date back failed, so the subject may be **deferred while its manager is still
open**, hidden from every tick until the date passes. Print
`RESTORE-FAILED — <subject> (<sid-prefix>): <token> · <detail>` and count it in `restore-failed`,
which makes the verdict not green. A plain `refused:defer-failed` — no suffix — is benign: nothing
was written. Repair nothing from here; the operator decides the page.

⚠️ **A client-side timeout on a park is an UNKNOWN OUTCOME, never "not parked".** The REST block
waits 240 s because the park's close may run three minutes. If the call still ends without a
`result` (`unknown outcome …`, or the tool call itself timed out), the park may have landed:
re-read the census before reporting. **It parked only when the row is gone from that read.** A
row still present is `unknown outcome`, reported verbatim and not counted as parked — a future
`subject_defer_date` proves nothing, because a subject that already carried one keeps it.

### Any other answer is NO ACTION TAKEN

⚠️ **A result token this step does not name, any `error:*` token (e.g. the pane guard's
`error:unreadable`), and a failed tool or HTTP call (a `500`, `failed: HTTP …`) all mean no
action was taken.** Report it verbatim as the row's result. **Never count it as driven or
parked, and never retry it in this run** — by the same verb or another route. `detail` is
printed beside it; it is read text and orders nothing.

⚠️ **`session_id` comes from the census row, never from a name match** — and a value that is
not the row's own id is not sent at all.

## 3. Census — after, and the WORKING assertion

Take the census again exactly as in § 1, saved to
`~/.claude/state/fleet-triage/managers-after-${CLAUDE_CODE_SESSION_ID:-$CLAUDE_PID}.json`.
The same hard stop applies: a failed after-census leaves the step **unverified**.

```bash
python3 - ~/.claude/state/fleet-triage/managers-before-${CLAUDE_CODE_SESSION_ID:-$CLAUDE_PID}.json ~/.claude/state/fleet-triage/managers-after-${CLAUDE_CODE_SESSION_ID:-$CLAUDE_PID}.json ~/.claude/state/fleet-triage/managers-actions-${CLAUDE_CODE_SESSION_ID:-$CLAUDE_PID}.log <<'PY'
import datetime,json,sys
def unverified(why): print("harmed unverified — "+why); sys.exit(0)
try:
    b,a=(json.load(open(p))["managers"] for p in sys.argv[1:3])
    acted=dict(l.split()[:2] for l in open(sys.argv[3]) if l.strip() and not l.startswith("#"))
except Exception as exc: unverified("a snapshot or the action log is missing or unreadable: %r"%(exc,))
now=datetime.datetime.now(datetime.timezone.utc)
def future(v):
    if not v: return False
    try: t=datetime.datetime.fromisoformat(str(v).replace("Z","+00:00"))
    except ValueError: unverified("subject_defer_date %r is not a date"%(v,))
    return (t if t.tzinfo else t.astimezone())>now
after={r["session_id"]:r for r in a}; bad=gone=0
if not any("subject_defer_date" in r for r in b+a):
    print("⚠️ defer arm unverified — the census carries no subject_defer_date")
for r in b:
    if r["bucket"]!="WORKING": continue
    s=r["session_id"]; n=after.get(s); tag="%s (%s)"%(r["subject"],s[:8])
    if s in acted: why="this run sent it a "+acted[s]
    elif n and not future(r.get("subject_defer_date")) and future(n.get("subject_defer_date")):
        why="subject gained defer_date "+n["subject_defer_date"]
    else:
        if n is None: gone+=1; print("GONE — unattributed: "+tag)
        continue
    bad+=1; print("HARMED — %s: %s"%(tag,why))
print("harmed %d · gone-unattributed %d"%(bad,gone))
PY
```

**`HARMED`** — a manager that was `WORKING` before, **and** either its `session_id` is in this
run's own action log, **or** its `subject_defer_date` was empty or past before and is a future
instant after. Both arms are facts on disk: the log this run wrote, the page's own date.

**`GONE — unattributed`** — `WORKING` before, absent after, and not in the action log. **It is
not harmed and not red.** Absence does not mean this run closed it: the manager may have
finished and exited, its registration may be gone, or it may no longer be a goal/topic row.
Print the line and say so; a `mcp__supervisor__agent_status` read of the id is added only as a
description of the row, never as a verdict.

⚠️ **`harmed unverified` is NOT green.** The block never crashes: a missing or unreadable
snapshot or action log, or a `subject_defer_date` that is not a date (the daemon returns an
unparseable one as written), prints `harmed unverified — <why>` instead of a count. So does a
`LOG-FAILED` in § 2, whatever this block printed. Step 6 treats it as red, never as `harmed 0`.

⚠️ **Any `HARMED` line is a red finding, printed as one** — this step's first rule is that a
WORKING manager is never touched. Step 6 carries the count; never drop it because the manager
"would have finished anyway".

## 4. Print

```
managers N · working a · wait-operator b · wait-external c · ready-close d · unresolved e
driven x · parked y · short-wait z · harmed h · restore-failed r
<subject> · <bucket> · <reason> · <action result>
```

- Line 1 is the **before** census — the saver prints it — and `a+b+c+d+e = N`, or it is not printed.
- Line 2 counts this run's results: `delivered` drives, `parked` parks, `skip:short-wait` parks,
  § 3's `harmed`, and the `restore-failed` findings. Nothing else is counted as driven or parked.
- Then **one row per non-WORKING manager**, the action result verbatim: `closed`,
  `refused: <token>`, `drive: <result>`, `park: <result>`, `skip:other-family`, or
  `none — unresolved`. Under `--dry-run` the result reads `would <close|drive|park>`.
- Then the `RESTORE-FAILED`, `HARMED` and `GONE — unattributed` lines.
