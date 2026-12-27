import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import type { RunningSession } from "./types";

const session = (fields: Partial<RunningSession>): RunningSession => ({
  id: "11111111-aaaa",
  name: "Worker",
  type: "interactive",
  status: "idle",
  cwd: "/work",
  tab: "none",
  can_show: false,
  can_attach: false,
  can_detach: false,
  ...fields,
});

const detached = session({ id: "d-1", name: "Fleet Pusher", can_attach: true });
const attached = session({
  id: "a-1",
  name: "Fix the board",
  tab: "open",
  status: "busy",
  can_show: true,
  can_detach: true,
  page: { vault: "private-personal", kind: "task", title: "Fix the Board" },
});
const headless = session({ id: "h-1", name: "Reviewer", type: "headless" });

let sessions: RunningSession[];
let warnings: string[];
let listStatus: number;
let refusal: string;
let posts: string[];

describe("App", () => {
  beforeEach(() => {
    sessions = [detached, attached, headless];
    warnings = [];
    listStatus = 200;
    refusal = "";
    posts = [];
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        posts.push(url);
        const message = refusal;
        return { ok: !message, status: message ? 409 : 200, json: async () => ({ error: { message } }) };
      }
      return { ok: listStatus === 200, status: listStatus, json: async () => ({ sessions, warnings }) };
    });
  });
  afterEach(() => vi.unstubAllGlobals());

  const tile = async (name: string) =>
    (await screen.findByRole("heading", { name })).closest("li") as HTMLElement;
  const buttons = (within_: HTMLElement) =>
    within(within_).queryAllByRole("button").map((button) => button.textContent);

  it("lists sessions with and without a page", async () => {
    render(<App />);
    expect(await tile("Fleet Pusher")).toHaveTextContent("no task, goal or topic");
    const link = within(await tile("Fix the board")).getByRole("link", { name: "Fix the Board" });
    expect(link).toHaveAttribute("href", "obsidian://open?vault=private-personal&file=Fix%20the%20Board");
    expect(screen.getAllByRole("listitem")).toHaveLength(3);
  });

  it("links the name itself when it repeats the page's title", async () => {
    sessions = [{ ...attached, name: "Fix the Board Goal Manager" }];
    render(<App />);
    const links = within(await tile("Fix the Board Goal Manager")).getAllByRole("link");
    expect(links.map((link) => link.textContent)).toEqual(["Fix the Board Goal Manager"]);
  });

  it("offers only the buttons the daemon says will work", async () => {
    render(<App />);
    expect(buttons(await tile("Fleet Pusher"))).toEqual(["Attach"]);
    expect(buttons(await tile("Fix the board"))).toEqual(["Show", "Detach"]);
    expect(buttons(await tile("Reviewer"))).toEqual([]);
  });

  it.each([
    ["Fleet Pusher", "Attach", "/api/1.0/sessions/d-1/attach"],
    ["Fix the board", "Show", "/api/1.0/sessions/a-1/attach"],
    ["Fix the board", "Detach", "/api/1.0/sessions/a-1/detach"],
  ])("%s: %s posts once and reads the list again", async (name, label, url) => {
    render(<App />);
    const button = within(await tile(name)).getByRole("button", { name: label });
    sessions = [headless];
    fireEvent.click(button);
    expect(button).toBeDisabled();
    await waitFor(() => expect(screen.getAllByRole("listitem")).toHaveLength(1));
    expect(posts).toEqual([url]);
  });

  it("shows the reason of a refusal", async () => {
    refusal = "attached-elsewhere: the session is already open in another terminal (ttys004)";
    render(<App />);
    fireEvent.click(within(await tile("Fleet Pusher")).getByRole("button", { name: "Attach" }));
    expect(await screen.findByRole("status")).toHaveTextContent("already open in another terminal (ttys004)");
  });

  it("filters by the summary and by search", async () => {
    render(<App />);
    await tile("Reviewer");
    fireEvent.click(screen.getByRole("button", { name: "1 headless" }));
    expect(screen.getAllByRole("listitem")).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "2 without a page" }));
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "3 running" }));
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "board fix" } });
    expect(screen.getAllByRole("listitem")).toHaveLength(1);
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "nothing" } });
    expect(screen.getByText("No session matches.")).toBeInTheDocument();
  });

  it("says when the list or one of its sources cannot be read", async () => {
    warnings = ["WezTerm tabs could not be read"];
    const { unmount } = render(<App />);
    expect(await screen.findByRole("alert")).toHaveTextContent("WezTerm tabs could not be read");
    unmount();
    listStatus = 500;
    render(<App />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Sessions could not be read: claude-wrapper answered 500");
    expect(screen.queryByText("No session matches.")).toBeNull();
  });
});
