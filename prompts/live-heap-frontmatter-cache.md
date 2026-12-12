---
status: draft
---

# Prune the frontmatter cache to the keys its consumers read

<summary>
- The daemon keeps a page's parsed frontmatter in memory between scans, so a page whose mtime and size are unchanged is served without an open.
- It currently keeps the page's ENTIRE frontmatter — roughly 30 keys per page over 15 309 pages — to answer three questions.
- The two places that read it between them ask for exactly three keys.
- Retaining the other ~27 is the single largest consumer of the daemon's live heap: 116.86 MB of a 434 MB live set, measured on the running daemon.
- Under the daemon's memory limit that retention drags the GC target down to the live set, so the runtime collects continuously instead of on allocation growth.
- The cache stays; only what it retains changes.
- A page served from the cache returns the same shape as a page read fresh, so a caller cannot see whether it hit or missed.
- A future caller that needs a fourth key fails a test naming the missing key, instead of silently reading an empty value — the scan covers the two known consumers, so a consumer added in a third file still needs the key added here.
- Existing behaviour, timing and hit-rate are unchanged.
</summary>

<objective>
Cut the daemon's retained live heap by storing only the frontmatter keys the cache's consumers actually read, so the GC target is set by allocation growth rather than clamped to the live set — without losing the cache's hit-rate benefit.
</objective>

<context>
Read CLAUDE.md for project conventions.

The cache lives in `pkg/frontmatter_cache.go`. Its shape today:

- `frontmatterStamp` holds `modTime`, `size`, and `fields map[string]string` — the whole parsed frontmatter.
- `FrontmatterCache.fields(ctx, path)` stats the page, returns the cached map when `(mtime, size)` is unchanged, otherwise re-reads it with `readFrontmatter` and stores the result.
- `FrontmatterCache.store(path, info, fields)` writes the stamp.
- `FrontmatterCache.retain(...)` drops entries for pages no longer on disk.

Its two non-test consumers, and exactly what they read:

- `pkg/terminal_task.go` — `dirAnchoredTaskResolver` reads `claude_session_id`, `status`, `defer_date`.
- `pkg/keepalive_page_source.go` — reads `claude_session_id`, `status`.

The parser, `readFrontmatter` in `pkg/terminal_task.go`, must keep returning the full map: it is also used by callers that are not the cache.

Measured on the live daemon (2026-12-12, `inuse_space` heap profile, pid 578): the frontmatter cache retains **116.86 MB** — `readFrontmatter` 64.06 MB flat, `bufio.Scanner.Text` 39.50 MB, `FrontmatterCache.store` 13.30 MB — against a `HeapAlloc` of 434 MB and a `GOMEMLIMIT` of 384 MiB, with `NextGC` sitting at or below `HeapAlloc`.
</context>

<requirements>
1. In `pkg/frontmatter_cache.go`, declare the retained key set once, as a package-level slice named `cachedFrontmatterKeys`, holding `claude_session_id`, `status`, `defer_date` in that order. Give it a doc comment that names the two consumers and states that adding a consumer for a new key means adding it here first.

2. Add a helper `retainFrontmatterKeys(fields map[string]string) map[string]string` that returns a new map containing only the keys in `cachedFrontmatterKeys` that are present, preserving their values. Do not mutate the input.

3. Change `FrontmatterCache.fields` so the map it RETURNS is the pruned map on a miss as well as on a hit. Today a miss returns whatever `readFrontmatter` produced; after this change a miss must prune before storing and before returning. This is load-bearing: a caller that reads a non-retained key must see the same absence on the first read as on the tenth, not a value that disappears once the page is cached.

4. Keep `FrontmatterCache.store` taking a map, but document that it receives an already-pruned map. Do not prune inside `store` — pruning in two places is how the miss path and the hit path drift apart.

5. Do not change `readFrontmatter`. It must keep returning the page's full frontmatter for its non-cache callers.

6. Do not change the cache's `(mtime, size)` invalidation, its `retain` sweep, or `NewFrontmatterCache`. Hit-rate behaviour is not in scope.

7. Tests, in `pkg/frontmatter_cache_test.go` (Ginkgo/Gomega, matching the existing specs):
   - A page carrying a key outside the retained set returns that key as absent — both on the first (miss) read and on the second (hit) read, asserted in one spec so a divergence between the two paths fails.
   - A retained key the page does not carry is **absent** from the returned map, not present with an empty string — that is the distinction `retainFrontmatterKeys` introduces and nothing else pins it.
   - The three retained keys still return their values on both reads.
   - The existing specs must pass unchanged; they assert `fields["status"]`, which stays retained.

8. Boundary test — the cache sits between `readFrontmatter` and two consumers, and the compiler cannot see that a consumer's key is missing from `cachedFrontmatterKeys`. Add one spec that pins the contract mechanically: parse the two consumer files for the frontmatter keys they index (`fields["..."]`) and assert every key found is in `cachedFrontmatterKeys`. Read the files as `terminal_task.go` and `keepalive_page_source.go` — **relative to the package directory, not `pkg/…`**: `go test` runs a package's specs with the package dir as the working directory, so a `pkg/`-prefixed path fails on open. Fail with the missing key named. A future consumer that reads a new key then fails a test instead of silently reading "".

9. Before finishing: re-run `<verification>` and confirm it passes, and walk requirements 1–8 against the change.
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
- Do not change any caller's signature or behaviour: `FrontmatterCache.fields` keeps returning `(map[string]string, error)`.
- Do not touch `pkg/flagged_rows_vaultapi.go`, `pkg/flagged_tick_ledger.go` or the sweep-gate cache — other work owns those paths.
- Do not raise `GOMEMLIMIT` anywhere; it is a non-goal of the task this serves.
- Repo-relative paths only.
</constraints>

<verification>
make precommit-go
</verification>

Note for the reader: `make precommit` does NOT run the Go suite in this repo — `go-test` is folded into `precommit-go` only, so a `precommit` here would pass whatever `pkg/` does. `precommit-go` runs `tidy` / `format` / `lint` / `go test -count=1 ./...`.
