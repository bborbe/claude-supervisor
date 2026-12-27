import { namedAfterPage, pageUrl, shortCwd, statusLabel, tabLabel } from "./model";
import type { TabAction } from "./api";
import type { RunningSession } from "./types";

export default function SessionTile({
  session,
  pending,
  onMove,
}: {
  session: RunningSession;
  pending: boolean;
  onMove: (session: RunningSession, action: TabAction) => void;
}) {
  const button = (label: string, action: TabAction, title: string) => (
    <button type="button" title={title} disabled={pending} onClick={() => onMove(session, action)}>
      {label}
    </button>
  );
  const name = session.name || "Unnamed session";
  const { page } = session;
  const nameIsLink = namedAfterPage(session);
  const facts = [session.type, tabLabel(session), nameIsLink && page?.kind].filter(Boolean).join(" · ");
  return (
    <li className={`tile status-${session.status || "unknown"}`} data-session-id={session.id}>
      <div className="tile-main">
        <h2>
          {page && nameIsLink ? (
            <a href={pageUrl(page)} title={`Open the ${page.kind} in Obsidian`}>
              {name}
            </a>
          ) : (
            name
          )}
        </h2>
        <p className="meta">
          <span className="status">{statusLabel(session.status)}</span> · {facts}
        </p>
        {page && !nameIsLink && (
          <p className="meta">
            {page.kind}:{" "}
            <a href={pageUrl(page)} title="Open in Obsidian">
              {page.title}
            </a>
          </p>
        )}
        {!page && <p className="meta">no task, goal or topic</p>}
        <p className="meta mono" title={`${session.id}\n${session.cwd}`}>
          {session.id.slice(0, 8)} {shortCwd(session.cwd)}
        </p>
      </div>
      <div className="actions">
        {session.can_show && button("Show", "attach", "Bring this session's tab to the front")}
        {session.can_attach && button("Attach", "attach", "Open a terminal tab on this running session")}
        {session.can_detach && button("Detach", "detach", "Close the tab. The session keeps running")}
      </div>
    </li>
  );
}
