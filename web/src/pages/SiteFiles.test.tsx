import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { meKey } from "@/api/auth";
import { SiteFilesPage } from "./SiteFiles";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const entry = (name: string, type = "file") => ({ name, type, size: 5, mode: "-rw-r--r--", mtime: "2026-12-26T00:00:00Z" });
const site = { id: 7, domain: "app.example.com", aliases: [], managed: true, source: "created", kind: "php", status: "active", app: {} };

afterEach(() => vi.restoreAllMocks());

function renderPage(readOnly = false) {
  const posts: { url: string; body: unknown }[] = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = String(input);
    if (init?.method === "POST") {
      posts.push({ url, body: JSON.parse(String(init.body)) });
      return url.endsWith("/zip") ? json({ url: "/api/v1/sites/7/files/zip/T" }) : new Response(null, { status: 204 });
    }
    if (url.includes("/files?path=public%2Fimg")) return json({ entries: [entry("a.txt")], read_only: readOnly, root: "/x" });
    if (url.includes("/files?")) return json({ entries: [entry("img", "dir"), entry("a.txt"), entry("b.txt")], read_only: readOnly, root: "/x" });
    return url.endsWith("/sites/7") ? json(site) : json({});
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(meKey, { user: { id: 1, username: "admin", role: "admin" }, csrf_token: "t" });
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/sites/7/files?path=public"]}>
        <Routes>
          <Route path="/sites/:id/files" element={<SiteFilesPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return posts;
}

it("downloads the ticked files as one .zip", async () => {
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  const posts = renderPage();
  await userEvent.click(await screen.findByLabelText("Select img"));
  await userEvent.click(screen.getByLabelText("Select b.txt"));
  expect(screen.getByText("2 selected")).toBeInTheDocument();
  expect(screen.getByLabelText("Select all")).toBePartiallyChecked();
  await userEvent.click(screen.getByRole("button", { name: "Download .zip" }));
  await vi.waitFor(() => expect(click).toHaveBeenCalledOnce());
  expect(posts).toEqual([{ url: "/api/v1/sites/7/files/zip", body: { path: "public", names: ["img", "b.txt"] } }]);
  expect((click.mock.contexts[0] as HTMLAnchorElement).getAttribute("href")).toBe("/api/v1/sites/7/files/zip/T");
});

it("selects everything, and forgets it in another folder", async () => {
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  const posts = renderPage();
  await userEvent.click(await screen.findByLabelText("Select all"));
  expect(screen.getByText("3 selected")).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Download .zip" }));
  expect(posts[0]?.body).toEqual({ path: "public", names: [] }); // the whole folder
  await userEvent.click(screen.getByRole("button", { name: "img" }));
  expect(await screen.findByLabelText("Select a.txt")).not.toBeChecked();
  expect(screen.queryByText(/selected/)).not.toBeInTheDocument();
});

it("deletes the ticked files after asking", async () => {
  const ask = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValue(true);
  const posts = renderPage();
  await userEvent.click(await screen.findByLabelText("Select a.txt"));
  await userEvent.click(screen.getByLabelText("Select b.txt"));
  const del = screen.getByRole("button", { name: "Delete" });
  await userEvent.click(del);
  expect(posts).toEqual([]);
  expect(ask.mock.calls[0]?.[0]).toContain("a.txt\nb.txt");
  await userEvent.click(del);
  await vi.waitFor(() => expect(posts.map((p) => p.body)).toEqual([{ path: "public/a.txt" }, { path: "public/b.txt" }]));
});

it("only offers the download on a read-only site", async () => {
  renderPage(true);
  await userEvent.click(await screen.findByLabelText("Select a.txt"));
  expect(screen.getByRole("button", { name: "Download .zip" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
});
