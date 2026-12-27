import { useCallback, useEffect, useRef, useState } from "react";
import { fetchSessions, moveTab, subscribeSessions, type TabAction } from "./api";
import { FILTERS, visibleSessions, type Filter } from "./model";
import SessionTile from "./SessionTile";
import type { RunningSession, RunningSessionList } from "./types";

// How long a result stays on screen.
const NOTICE_MS = 8000;

export default function App() {
  const [list, setList] = useState<RunningSessionList | null>(null);
  const [error, setError] = useState("");
  const [linked, setLinked] = useState(true);
  const [notice, setNotice] = useState<{ text: string; failed: boolean } | null>(null);
  const [filter, setFilter] = useState<Filter>("all");
  const [search, setSearch] = useState("");
  const [pending, setPending] = useState<ReadonlySet<string>>(new Set());

  // Only the newest read may land: an older one answers later when the daemon is slow.
  const newest = useRef(0);
  const load = useCallback(async () => {
    const read = ++newest.current;
    try {
      const next = await fetchSessions();
      if (read !== newest.current) return;
      setList(next);
      setError("");
    } catch (err) {
      if (read === newest.current) setError((err as Error).message);
    }
  }, []);

  useEffect(() => {
    void load();
    return subscribeSessions(() => void load(), setLinked);
  }, [load]);

  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => setNotice(null), NOTICE_MS);
    return () => window.clearTimeout(timer);
  }, [notice]);

  const move = useCallback(
    async (session: RunningSession, action: TabAction) => {
      const name = session.name || session.id.slice(0, 8);
      setPending((ids) => new Set(ids).add(session.id));
      try {
        await moveTab(session.id, action);
        const done = action === "detach" ? "Tab closed, the session keeps running" : "Tab is in front";
        setNotice({ text: `${name}: ${done}`, failed: false });
      } catch (err) {
        setNotice({ text: `${name}: ${(err as Error).message}`, failed: true });
      }
      await load();
      setPending((ids) => {
        const next = new Set(ids);
        next.delete(session.id);
        return next;
      });
    },
    [load],
  );

  const sessions = list?.sessions ?? [];
  const shown = visibleSessions(sessions, filter, search);
  const problems = [
    ...(error ? [`Sessions could not be read: ${error}`] : []),
    ...(!error && !linked ? ["Connection to claude-wrapper lost, retrying. The list may be out of date."] : []),
    ...(list?.warnings ?? []),
  ];

  return (
    <main>
      <header>
        <h1>Claude Sessions</h1>
        <input
          type="search"
          aria-label="Search sessions"
          placeholder="Search name, task, folder or id"
          value={search}
          onChange={(event) => setSearch(event.target.value)}
        />
      </header>
      <div className="summary" role="group" aria-label="Filter sessions">
        {FILTERS.map(({ key, label, matches }) => (
          <button key={key} type="button" aria-pressed={filter === key} onClick={() => setFilter(key)}>
            <strong>{sessions.filter(matches).length}</strong> {label}
          </button>
        ))}
      </div>
      {problems.map((problem) => (
        <p key={problem} className="banner" role="alert">
          {problem}
        </p>
      ))}
      {!list && !error && <p className="meta">Loading…</p>}
      {list && shown.length === 0 && <p className="meta">No session matches.</p>}
      <ul className="tiles">
        {shown.map((session) => (
          <SessionTile
            key={session.id}
            session={session}
            pending={pending.has(session.id)}
            onMove={(s, action) => void move(s, action)}
          />
        ))}
      </ul>
      {notice && (
        <p className={`notice${notice.failed ? " failed" : ""}`} role="status">
          {notice.text}
        </p>
      )}
    </main>
  );
}
