import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { meKey } from "@/api/auth";
import type { AppStatus } from "@/api/types";
import { SiteAppPage } from "./SiteApp";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

const site = {
  id: 7,
  domain: "app.example.com",
  aliases: [],
  system_user: "app",
  root_path: "/home/app/app.example.com/public",
  php_version: "",
  managed: true,
  source: "created",
  kind: "node",
  app: { node: "24", start: "start", memory_mb: 512, port: 21000 },
  status: "active",
};
const running: AppStatus = {
  state: "active",
  enabled: true,
  restarts: 0,
  memory_bytes: 60 << 20,
  node_version: "24.24.0",
  node_latest: "24.24.0",
  http_status: 200,
  exposed: false,
  variables: ["API_KEY"],
};

// jsdom has none; these tests don't follow the jobs they start.
vi.stubGlobal(
  "EventSource",
  class {
    addEventListener() {}
    close() {}
  },
);
afterEach(() => vi.restoreAllMocks());

function renderPage(status: Partial<AppStatus> = {}, siteFields: object = {}) {
  const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (url, init) => {
    const u = String(url);
    if (init?.method && init.method !== "GET") return json({ job_id: "j", site_id: 7 }, 202);
    if (u.endsWith("/sites/7/app")) return json({ ...running, ...status });
    if (u.includes("/node/versions")) return json({ versions: [{ major: "24", version: "24.24.0", eol: "2028-04-30" }] });
    if (u.endsWith("/sites/7")) return json({ ...site, ...siteFields });
    return json({});
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(meKey, { user: { id: 1, username: "admin", role: "admin" }, csrf_token: "t" });
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/sites/7/app"]}>
        <Routes>
          <Route path="sites/:id/app" element={<SiteAppPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return () => {
    const call = fetchSpy.mock.calls.filter(([, init]) => init?.method && init.method !== "GET").at(-1)!;
    return { method: call[1]!.method, url: String(call[0]), body: call[1]!.body ? JSON.parse(call[1]!.body as string) : undefined };
  };
}

it("shows a running app and saves pasted variables", async () => {
  const sent = renderPage();
  expect(await screen.findByText("running")).toBeInTheDocument();
  expect(screen.getByText("API_KEY")).toBeInTheDocument();
  await userEvent.click(screen.getByLabelText("Add or change"));
  await userEvent.paste('# mine\nTOKEN="a b"\nEMPTY=');
  await userEvent.click(screen.getAllByRole("button", { name: "Save and restart" })[1]!);
  expect(sent()).toMatchObject({ method: "PUT", body: { set: { TOKEN: "a b", EMPTY: "" } } });
  expect(sent().url).toMatch(/\/sites\/7\/app\/variables$/);
  expect(screen.getByLabelText("Add or change")).toHaveValue("");
});

it("explains a crash and offers a Node.js update", async () => {
  renderPage({ state: "failed", result: "oom-kill", http_status: 0, node_version: "24.1.0" });
  expect(await screen.findByText("crashed")).toBeInTheDocument();
  expect(screen.getByText(/more RAM than its limit/)).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Update" })).toBeInTheDocument();
});

it("switches the single-page app option of a static site", async () => {
  const sent = renderPage({}, { kind: "static", app: { spa: true } });
  await userEvent.click(await screen.findByRole("checkbox", { name: /Single-page app/ }));
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(sent()).toMatchObject({ method: "PUT", body: { spa: false } });
});
