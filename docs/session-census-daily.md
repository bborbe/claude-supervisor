# The day-end idle census

The daemon writes one dated entry per local day under the goal page's `# Results`
heading, from the same three instruments the retired Python job used. This page is the
contract: what the entry says, which dependencies it calls, how it is placed, and when
it runs.

This is not `docs/session-census.md`. That page describes the per-minute census — the
eleven Prometheus series and the closed label enums. This one describes the day-end
entry, which writes a vault page and pushes no metric at all.

## The entry

The shape is frozen to `pkg/sessioncensus/testdata/daily-entry.md`, a real capture of
`claude-session-census-daily.py --dry-run` (2026-12-10 18:52, exit 0, 19 lines). Its
sha256 is pinned at
`d3ece0fbffb654e1c03b435c7370e1c38dc2a36d965fcde87f1ef8a86dbc4c77`; a parity test
renders the same text from a synthetic input, and a second, different input renders a
different text. **The fixture is the oracle and is never regenerated from the Go
renderer** — regenerating it would let the renderer assert itself.

Three lines differ from the Python's output, and only these three:

1. the heading's carrier names the daemon tick instead of the launchd label;
2. the `Schedule:` line names the daemon tick, its configured time and the `daemon pid`,
   instead of a plist's `StartCalendarInterval`;
3. the census bullet reads `- in-process snapshot → \`claude_sessions_total <n>\``,
   dropping both the `claude-session-census.py` source and the trailing
   `— (dry run …)` segment, because there is no second run to quote.

Everything else — the registry status split, the activity buckets, both idle
populations, the closable and not-closable lists, and every parked reason — is
byte-identical to the capture. Session identifiers are eight-character placeholders
(`0000000N`) and names are `Placeholder …`, because this repository is public.

## The instruments

Three readers, all in-process:

| Instrument | Source | Bound |
|---|---|---|
| the census total | the in-process snapshot (`len(Census.Sessions)`) | none — no I/O |
| the registry status split | `pkg.SessionRegistry` entries (`RegistryEntry.Status`) | none — no I/O |
| the idle buckets and both idle populations | in-process (`pkg/sessionactivity`) | 120 s timeout |
| the parked verdict for one idle session | in-process (`pkg/reapcloser`) | none — no subprocess |
| the goal page | a read through the writer | 45 s |
| the compare-and-swap | retried on a moved signature | 3 attempts |

Both readers are now Go ports: `pkg/sessionactivity` is the port of the installed
session-activity probe (it reads the Claude project transcripts with its own
watching-state file), and `pkg/reapcloser` is the port of
`scripts/reap-closer.py`; both this census and the sweep gate call `pkg/reapcloser`,
so there is exactly one `PARKED_RE` — the classifier the fleet reaps on. The daily
entry's activity line keeps the `session-activity.py --json` label the pinned parity
fixture captured.

A failing instrument is a `FAIL <reason>` line and **no entry** — never an entry quoting
zero. A classifier that exits non-zero lists that session as not-closable with the
classifier's own reason rather than dropping it.

## Placement and the second writer

The entry goes at the index of the first line after `# Results` whose content starts
with `## `, so it sits above the newest existing entry and the page stays newest-first.
A page with no `# Results` heading fails and writes nothing; the entry is never appended
at the end.

The goal page has a second live writer — its own manager session appends `# Results`
entries — so the write is an optimistic compare-and-swap on the page's
`(mtime, size, inode)` signature: taken before the read, re-taken **after** the new page
is staged and immediately before the rename, and a change abandons the attempt and
re-reads. Staging a ~443 KB page takes long enough for a concurrent append to land, which
is why the re-stat cannot precede the stage.

The staged file lives outside the vault (`~/.claude/state/idle-census`), so no `.tmp`
sibling ever appears for the vault's git sync to pick up, and the rename is atomic so a
truncating write cannot destroy a page carrying hundreds of dated entries.

## When it runs

At the local wall-clock time set by `--session-census-daily-at` (default `23:55`). A
daemon that starts **after** that time on a date with no entry runs once immediately —
the catch-up launchd gave for free by running a missed `StartCalendarInterval` job — and
a daemon that starts before it does not fire early. The date key makes every path
idempotent: a restart, a re-bootstrap or a hand-run cannot produce a second entry for the
same date.

`--session-census-daily-once` is the hand-run form: it renders and writes the entry for
the current local date and exits, obeying the same skip path. It exists so a missed day
can be recovered by hand and so a spec can drive one run without waiting for 23:55.

23:55 occurs exactly once in both directions of a DST change at this latitude, so the gap
to the next run is 23 h or 25 h and the date key still yields one entry per date.

## Retirement

The entry's carrier was `de.bborbe.claude-session-census-daily`, a launchd job running
`claude-session-census-daily.py` at `StartCalendarInterval` 23:55. That job, its plist in
both `~/Library/LaunchAgents/` and `~/.claude/scripts/`, and both copies of its script are
retired once the Go tick has written one real entry. The launchd job is the only writer
this page has ever had besides a person, so a missing heading after retirement is the
tick's own failure signal — there is no fallback.

## Known limits

- A session anchored only through `metrics_sessions[]` reads as an unknown role, because
  the vault-api index serves only `claude_session_id`. The parity test compares shape, not
  that row.
- The entry's activity line reports the probe's buckets as the probe computed them; a
  probe failure is a `FAIL`, never a bucket of zero.
- The `Schedule:` line states the daemon's configured time, not a plist's — after
  retirement there is no plist to read, and a hardcoded "23:55" would be a claim rather
  than a reading.
