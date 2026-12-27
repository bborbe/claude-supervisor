// api.ts is the only module that talks to claude-wrapper.
import type { RunningSessionList } from "./types";

const SESSIONS_URL = "/api/1.0/running-sessions";

export type TabAction = "attach" | "detach";

// errorText reads the daemon's `{"error":{"message":"<token>: <reason>"}}`.
async function errorText(response: Response): Promise<string> {
  try {
    const body = (await response.json()) as { error?: { message?: string } };
    if (body.error?.message) return body.error.message;
  } catch {
    // Not JSON: the status is all there is.
  }
  return `claude-wrapper answered ${response.status}`;
}

export async function fetchSessions(signal?: AbortSignal): Promise<RunningSessionList> {
  const response = await fetch(SESSIONS_URL, { signal });
  if (!response.ok) throw new Error(await errorText(response));
  return (await response.json()) as RunningSessionList;
}

// moveTab opens or focuses a session's tab (attach), or closes it (detach). The
// session keeps running either way.
export async function moveTab(id: string, action: TabAction): Promise<void> {
  const url = `/api/1.0/sessions/${encodeURIComponent(id)}/${action}`;
  const response = await fetch(url, { method: "POST" });
  if (!response.ok) throw new Error(await errorText(response));
}

// subscribeSessions calls onChange when the list changed, and onLink with whether
// the daemon is reachable. EventSource reconnects on its own.
export function subscribeSessions(onChange: () => void, onLink: (up: boolean) => void): () => void {
  // jsdom has no EventSource.
  if (typeof EventSource === "undefined") return () => undefined;
  const source = new EventSource(`${SESSIONS_URL}/events`);
  source.addEventListener("sessions", onChange);
  source.addEventListener("open", () => onLink(true));
  source.addEventListener("error", () => onLink(false));
  return () => source.close();
}
