import type { RunningSession } from "./types";

export type Filter = "all" | "unlinked" | "no-tab" | "headless";

export const FILTERS: { key: Filter; label: string; matches: (s: RunningSession) => boolean }[] = [
  { key: "all", label: "running", matches: () => true },
  { key: "unlinked", label: "without a page", matches: (s) => !s.page },
  { key: "no-tab", label: "ready to attach", matches: (s) => s.can_attach },
  { key: "headless", label: "headless", matches: (s) => s.type === "headless" },
];

export function visibleSessions(sessions: RunningSession[], filter: Filter, search: string): RunningSession[] {
  const matches = FILTERS.find((f) => f.key === filter)?.matches ?? (() => true);
  const words = search.toLowerCase().split(/\s+/).filter(Boolean);
  return sessions.filter((session) => {
    const text = [session.name, session.id, session.cwd, session.page?.title ?? ""].join(" ").toLowerCase();
    return matches(session) && words.every((word) => text.includes(word));
  });
}

// statusLabel names what the session does. The registry's `shell` is a session
// whose own shell command is still running.
export function statusLabel(status: string): string {
  switch (status) {
    case "busy":
    case "shell":
      return "working";
    case "waiting":
      return "waiting for input";
    case "":
      return "status unknown";
    default:
      return status;
  }
}

// tabLabel says where the session shows. A headless session never has a tab, so
// it says nothing.
export function tabLabel(session: RunningSession): string {
  switch (session.tab) {
    case "open":
      return "tab open";
    case "elsewhere":
      return "open in another terminal";
    case "unknown":
      return "tab unknown";
    default:
      return session.type === "headless" ? "" : "no tab";
  }
}

// namedAfterPage reports a session called like its page, or like its page plus a
// role ("<goal> Goal Manager"): repeating the title would say nothing new.
export function namedAfterPage(session: RunningSession): boolean {
  return Boolean(session.page) && session.name.startsWith(session.page!.title);
}

// shortCwd writes the home directory as `~`.
export function shortCwd(cwd: string): string {
  return cwd.replace(/^\/(Users|home)\/[^/]+/, "~");
}

// pageUrl opens the vault page by its title, which is unique in a vault.
export function pageUrl(page: { vault: string; title: string }): string {
  return `obsidian://open?vault=${encodeURIComponent(page.vault)}&file=${encodeURIComponent(page.title)}`;
}
