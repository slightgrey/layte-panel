import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { meKey } from "@/api/auth";
import type { SiteDatabasesResponse } from "@/api/types";
import { SiteDatabasePage } from "./SiteDatabase";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

const site = {
  id: 7,
  domain: "shop.example.com",
  aliases: [],
  system_user: "shop",
  root_path: "/home/shop/shop.example.com/public",
  php_version: "8.4",
  managed: true,
  source: "created",
  kind: "php",
  wordpress: true,
  status: "active",
};
const row = { size: 1 << 20, system: false, managed: true, site_id: 7, main: false };
const two: SiteDatabasesResponse = {
  engine: "mysql",
  databases: [
    { ...row, name: "shop", user: "shop", in_use: true, can_drop: false, wordpress: true },
    { ...row, name: "shop_new", user: "shop_new", in_use: false, can_drop: true },
  ],
  used: 2,
  limit: 9,
  name_prefix: "shop_",
};

afterEach(() => vi.restoreAllMocks());

function renderPage(answer: SiteDatabasesResponse, role = "site") {
  const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (url, init) => {
    const u = String(url);
    if (init?.method === "POST") return json({ secrets: { db_name: "shop_x", db_user: "shop_x", db_password: "PW" } }, 201);
    if (init?.method === "DELETE") return new Response(null, { status: 204 });
    if (u.endsWith("/sites/7/databases")) return json(answer);
    if (u.includes("/files")) return json({ entries: [{ name: "a.sql", type: "file", size: 10, mtime: "2026-01-01T00:00:00Z" }] });
    if (u.endsWith("/sites/7")) return json(site);
    return json({});
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(meKey, { user: { id: 2, username: "shop", role, site_id: 7 }, csrf_token: "t" });
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/sites/7/database"]}>
        <Routes>
          <Route path="sites/:id/database" element={<SiteDatabasePage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return () => {
    const call = fetchSpy.mock.calls.filter(([, init]) => init?.method && init.method !== "GET").at(-1);
    return call && { method: call[1]!.method, url: String(call[0]), body: JSON.parse(call[1]!.body as string) };
  };
}

it("lists the databases, and a site login creates one with its prefix", async () => {
  const sent = renderPage(two);
  expect(await screen.findByText("in use")).toBeInTheDocument();
  expect(screen.getByText(/2 of 9 databases used/)).toHaveTextContent("You can create 7 more.");
  expect(screen.getByRole("button", { name: "Drop shop" })).toBeDisabled();

  await userEvent.click(screen.getByRole("button", { name: "Create database" }));
  await userEvent.type(screen.getByLabelText("Name"), "x");
  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  expect(sent()).toMatchObject({ method: "POST", url: "/api/v1/databases", body: { name: "shop_x", site_id: 7 } });
  expect(await screen.findByText("PW")).toBeInTheDocument();
});

it("drops a spare database after its name is typed", async () => {
  const sent = renderPage(two);
  await userEvent.click(await screen.findByRole("button", { name: "Drop shop_new" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByRole("button", { name: "Drop database" })).toBeDisabled();
  await userEvent.type(dialog.getByLabelText("Type shop_new to confirm"), "shop_new");
  await userEvent.click(dialog.getByRole("button", { name: "Drop database" }));
  expect(sent()).toMatchObject({ method: "DELETE", url: "/api/v1/databases/shop_new", body: { confirm: "shop_new" } });
});

it("makes you choose the database an import goes into", async () => {
  renderPage(two);
  await userEvent.click(await screen.findByRole("button", { name: "Import" }));
  const dialog = within(screen.getByRole("dialog"));
  await userEvent.selectOptions(dialog.getByLabelText("Database"), "shop_new");
  expect(dialog.getByRole("button", { name: "Import" })).toBeDisabled();
  await userEvent.type(dialog.getByLabelText("Type shop_new to confirm"), "shop_new");
  expect(dialog.getByRole("button", { name: "Import" })).toBeEnabled();
});

it("stops at the limit, and admins have none", async () => {
  renderPage({ ...two, used: 9 });
  expect(await screen.findByRole("button", { name: "Create database" })).toBeDisabled();
  expect(screen.getByText(/ask your admin for more/)).toBeInTheDocument();
});

it("suggests a name to admins, without a limit", async () => {
  renderPage({ ...two, used: 0, limit: 0, name_prefix: "" }, "admin");
  await userEvent.click(await screen.findByRole("button", { name: "Create database" }));
  expect(screen.getByLabelText("Name")).toHaveValue("shop_2");
  expect(screen.queryByText(/databases used/)).not.toBeInTheDocument();
});
