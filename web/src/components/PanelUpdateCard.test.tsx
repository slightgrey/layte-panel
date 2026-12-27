import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { PanelUpdate } from "@/api/types";
import { PanelUpdateCard } from "./PanelUpdateCard";

const base: PanelUpdate = { current: "0.1.49", supported: true, latest: null, checked_at: null, available: false, last: null };
const newer: PanelUpdate = {
  ...base,
  latest: { version: "0.1.50", url: "https://github.com/slightgrey/layte-panel/releases/tag/v0.1.50", published_at: "2026-12-28T10:00:00Z" },
  checked_at: "2026-12-28T11:00:00Z",
  available: true,
};
const running: PanelUpdate = {
  ...newer,
  last: { status: "running", from: "0.1.49", to: "0.1.50", step: "Downloading v0.1.50", started_at: "2026-12-28T11:01:00Z" },
};

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

function renderCard(reload = vi.fn()) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <PanelUpdateCard reload={reload} />
    </QueryClientProvider>,
  );
  return reload;
}

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("PanelUpdateCard", () => {
  it("checks, then offers the update only when there is a newer version", async () => {
    let answer: PanelUpdate = { ...newer, available: false, latest: { ...newer.latest!, version: "0.1.49" } };
    vi.spyOn(globalThis, "fetch").mockImplementation(async (url) => json(200, String(url).endsWith("/check") ? answer : base));
    renderCard();
    const check = await screen.findByRole("button", { name: "Check for updates" });
    expect(screen.queryByRole("button", { name: /Update to/ })).not.toBeInTheDocument();

    await userEvent.click(check);
    expect(await screen.findByText("You have the latest version.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Update to/ })).not.toBeInTheDocument();

    answer = newer;
    await userEvent.click(screen.getByRole("button", { name: "Check for updates" }));
    expect(await screen.findByRole("button", { name: "Update to v0.1.50" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Release notes/ })).toHaveAttribute("href", newer.latest!.url);
  });

  it("asks first, keeps going while the panel restarts, then reloads", async () => {
    // Answers to the status polls, in order; the panel is away for the second one.
    const polls = [() => json(200, newer), () => json(502, null), () => json(200, { ...running, current: "0.1.50", last: { ...running.last!, status: "succeeded" } })];
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async (_url, init) => (init?.method === "POST" ? json(202, running) : (polls.length > 1 ? polls.shift()! : polls[0]!)()));
    const reload = renderCard();

    await userEvent.click(await screen.findByRole("button", { name: "Update to v0.1.50" }));
    expect(fetchSpy.mock.calls.some((c) => c[1]?.method === "POST")).toBe(false);
    expect(screen.getByText("ssh you@your-server")).toBeInTheDocument(); // the way in if the panel doesn't come back
    await userEvent.click(screen.getByRole("button", { name: "Update now" }));

    expect(await screen.findByText(/Downloading v0.1.50/)).toBeInTheDocument();
    const post = fetchSpy.mock.calls.find((c) => c[1]?.method === "POST")!;
    expect(post[0]).toBe("/api/v1/settings/panel-update");
    expect(JSON.parse(post[1]!.body as string)).toEqual({ version: "0.1.50" });
    expect(screen.queryByRole("button", { name: /Update to/ })).not.toBeInTheDocument();

    expect(await screen.findByText(/The panel is restarting/, {}, { timeout: 4000 })).toBeInTheDocument();
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1), { timeout: 4000 });
  }, 12_000);

  it("shows how to recover when the panel stays away, and moves on if it returns", async () => {
    vi.useFakeTimers();
    let answer = () => json(200, running);
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => answer());
    const reload = renderCard();
    const pass = (seconds: number) => act(() => vi.advanceTimersByTimeAsync(seconds * 1000));

    // A long update that keeps answering isn't a problem.
    await pass(240);
    expect(screen.getByText(/Keep this page open; it reloads/)).toBeInTheDocument();

    answer = () => json(502, null);
    await pass(120); // a rollback can take this long
    expect(screen.getByText(/The panel is restarting/)).toBeInTheDocument();
    expect(screen.queryByText(/hasn't come back/)).not.toBeInTheDocument();

    await pass(75);
    expect(screen.getByText(/The panel hasn't come back yet/)).toBeInTheDocument();
    expect(screen.getByText("sudo journalctl -u layte-self-update -n 50")).toBeInTheDocument();
    expect(screen.getByText(/install\.sh \| sudo bash -s -- --version v0\.1\.49$/)).toBeInTheDocument();

    answer = () => json(200, { ...running, current: "0.1.50", last: { ...running.last!, status: "succeeded" } });
    await pass(5);
    expect(screen.queryByText(/hasn't come back/)).not.toBeInTheDocument();
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("shows a failed update and that the old version is back", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      json(200, { ...newer, last: { ...running.last!, status: "failed", error: "v0.1.50 didn't start properly", rolled_back: true } }),
    );
    const reload = renderCard();
    expect(await screen.findByText(/v0.1.49 was put back with its database/)).toBeInTheDocument();
    expect(screen.getByText("v0.1.50 didn't start properly")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Update to v0.1.50" })).toBeInTheDocument(); // can try again
    expect(reload).not.toHaveBeenCalled();
  });

  it("offers nothing on a development build", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(json(200, { ...base, current: "dev", supported: false }));
    renderCard();
    expect(await screen.findByText(/development build/)).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
