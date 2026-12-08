---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Confirm the digest's candidates

When: the hand-back reports `orphan`, `collision` or `unmanaged` > 0

### Confirming the digest's candidates

Read the payload the sweep hand-back named — **take the path off its `payload=` value and never recompute it from the round timestamp**: the agent sanitizes the timestamp into the filename, so a recomputed template names a file that does not exist. Work that file's `ORPHAN CANDIDATES`, `COLLISION CANDIDATES` and `UNMANAGED TOPICS` sections; those rows no longer ride the hand-back, only their counts do.

- **Orphan:** a candidate is open work with a dead session — for the operator to pick up or close, not a fault and not a stall. Report as its own group. `UNKNOWN` (check failed) is reported as unknown, never as clean.
- **Collision (Step 2c):** a shared subject is not automatically a collision — confirm the overlap is on the same artifact. On a real one, **tell both sides without asking** (read-only context):

  > "Read-only: `<other session>` also appears to be working on `<shared artifact>`. Flagging so you two don't duplicate or overwrite each other — I have not asked either of you to stop, and I have not decided who owns it."

  Then report it in Step 5's grouped report, as its own group. **Never draft a stand-down** — that is a course correction and needs the operator's yes.

  **Tell a pair once, not every round.** The sweep re-derives the same candidate from the same two rows every round, so an unguarded flag is re-sent each wake — measured 2026-12-07: one session received this exact message **4 times** from four round agents, after the ownership split was already recorded on the sibling task's page, and spent a reply turn on each. Before sending:
  - **Skip when an ownership split is recorded** — either task page's `# Progress` names which files each side owns for that artifact. The page is the coordination record; the flag has nothing to add to it.
  - **Skip a pair already told** whose two rows have not changed since. Key the record on the two session ids (sorted) plus the artifact, and store each row's `status`/`phase`. Rounds overlap, so every read-modify-write holds an exclusive lock and replaces the file atomically, and the pair is recorded as told only **after** delivery:

    ```bash
    python3 - claim "$SID_A" "$SID_B" "$ARTIFACT" "$STATE_A" "$STATE_B" <<'EOF'
    import fcntl, json, os, sys, tempfile, time
    d0 = os.path.expanduser(os.environ.get("CLAUDE_CONFIG_DIR", "~/.claude")) + "/state/fleet-drive"
    os.makedirs(d0, exist_ok=True); p = d0 + "/collision-told.json"
    mode, a, b, art, sa, sb = sys.argv[1:]
    key = "|".join(sorted([a, b])) + "|" + art
    want = sorted([a + "=" + sa, b + "=" + sb])
    with open(d0 + "/collision-told.lock", "w") as lk:
        fcntl.flock(lk, fcntl.LOCK_EX)
        try: d = json.load(open(p))
        except (OSError, ValueError): d = {}
        e = d.get(key, {})
        if mode == "claim":
            if e.get("told") == want or (e.get("pending") == want and time.time() - e.get("at", 0) < 900):
                print("SUPPRESS"); sys.exit(0)
            e.update(pending=want, at=time.time()); print("SEND")
        elif mode == "confirm": e = {"told": want}
        elif mode == "release": e.pop("pending", None); e.pop("at", None)
        d[key] = e
        fd, tmp = tempfile.mkstemp(dir=d0); json.dump(d, os.fdopen(fd, "w"), indent=1); os.replace(tmp, p)
    EOF
    ```

    Run it with `claim` as the first argument. `SUPPRESS` → send nothing and list the pair in Step 5's report as `already told, unchanged`. `SEND` → send the message to both sides; when both sends succeed run it again with `confirm`, and when either fails run it with `release` so the next round retries. A claim left by a round that died expires after 15 minutes. A changed `status`/`phase` on either side re-arms the flag — that is new information worth a message.
- **Unmanaged topic (Step 2d):** **suggest, never auto-spawn** a manager — report the topic, its live workers and the command that would start one. When the operator says go, apply the spawn readiness precondition. If the topic page is absent, suggest creating the page (manager work) together with the spawn.
