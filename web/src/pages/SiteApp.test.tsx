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
  app: { node: "24", start: "start", memory_mb: 512, port: 21000, current: {}, previous: {} },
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
  build_memory_mb: 900,
  total_memory_mb: 2000,
  free_memory_mb: 1028,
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
    const call = fetchSpy.mock.calls.filter(([, init]) => init?.method && init.method !== "GET").at(-1);
    if (!call) return undefined as never; // nothing was sent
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
  const sent = renderPage({}, { kind: "static", app: { spa: true, current: {}, previous: {} } });
  await userEvent.click(await screen.findByRole("checkbox", { name: /Single-page app/ }));
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(sent()).toMatchObject({ method: "PUT", body: { spa: false } });
});

it("deploys only what is saved, and shows the key for a private repository", async () => {
  const key = "ssh-ed25519 AAAA layte-app.example.com";
  const app = { ...site.app, repo: "git@github.com:a/b.git", can_roll_back: true, current: { dir: "releases/20261226113000", commit: "abcdef1234567" } };
  const sent = renderPage({ deploy_key: key }, { app });
  expect(await screen.findByText(key)).toBeInTheDocument();
  expect(screen.getByText(/commit abcdef1/)).toBeInTheDocument();
  await userEvent.type(screen.getByLabelText("Branch"), "dev");
  expect(screen.getByRole("button", { name: "Deploy" })).toBeDisabled();
  await userEvent.clear(screen.getByLabelText("Branch"));
  await userEvent.click(screen.getByRole("button", { name: "Deploy" }));
  expect(sent()).toMatchObject({ method: "POST" });
  expect(sent().url).toMatch(/\/sites\/7\/app\/deploy$/);
});

it("shows the RAM a build can get, and asks before one that won't fit", async () => {
  const ask = vi.spyOn(window, "confirm").mockReturnValue(false);
  const app = { ...site.app, repo: "https://github.com/a/b.git" };
  const sent = renderPage({ build_memory_mb: 217, free_memory_mb: 345, total_memory_mb: 957 }, { app });
  expect(await screen.findByText("345 MB free of 957 MB")).toBeInTheDocument();
  expect(screen.getByText("217 MB")).toBeInTheDocument();
  expect(screen.getAllByText("too little RAM")).toHaveLength(4);
  expect(screen.getByRole("alert")).toHaveTextContent(/Build on your computer/);

  await userEvent.click(screen.getByRole("button", { name: "Deploy" }));
  expect(ask).toHaveBeenCalledWith(expect.stringContaining("about 217 MB"));
  expect(sent()).toBeUndefined();

  // Installing alone needs less: it only asks when it also builds.
  await userEvent.click(screen.getByRole("checkbox", { name: /Also run the build script/ }));
  await userEvent.click(screen.getByRole("button", { name: "Install packages, build and restart" }));
  expect(ask).toHaveBeenCalledTimes(2);
  expect(sent()).toBeUndefined();
  ask.mockReturnValue(true);
  await userEvent.click(screen.getByRole("button", { name: "Install packages, build and restart" }));
  expect(sent()).toMatchObject({ method: "POST", body: { build: true } });
});

it("doesn't ask when a build fits, and hides the server's RAM from site logins", async () => {
  const ask = vi.spyOn(window, "confirm");
  const app = { ...site.app, repo: "https://github.com/a/b.git" };
  const sent = renderPage({ build_memory_mb: 450, free_memory_mb: 0, total_memory_mb: 0, plan_memory_mb: 512 }, { app });
  expect(await screen.findByText("should fit")).toBeInTheDocument();
  expect(screen.getByText(/limit is 512 MB/)).toBeInTheDocument();
  expect(screen.queryByText(/free of/)).not.toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Deploy" }));
  expect(ask).not.toHaveBeenCalled();
  expect(sent().url).toMatch(/\/app\/deploy$/);
});

it("asks for the variables of a Shopify app", async () => {
  const sent = renderPage({}, { app: { ...site.app, preset: "shopify-app" } });
  const box = await screen.findByLabelText("Add or change");
  expect(box).toHaveValue("SHOPIFY_API_KEY=\nSHOPIFY_API_SECRET=\nSHOPIFY_APP_URL=https://app.example.com\nSCOPES=");
  await userEvent.click(screen.getAllByRole("button", { name: "Save and restart" })[1]!);
  expect(sent().body).toEqual({ set: { SHOPIFY_APP_URL: "https://app.example.com" } });
});

it("deploys a Laravel site after saying what the first deploy replaces", async () => {
  const ask = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValue(true);
  const app = { repo: "https://github.com/a/b.git", current: {}, previous: {} };
  const sent = renderPage({ state: "", variables: [] }, { kind: "laravel", php_version: "8.4", app });
  expect(await screen.findByText(/PHP packages \(Composer\)/)).toBeInTheDocument();
  expect(screen.queryByLabelText("Setup script")).not.toBeInTheDocument();
  expect(screen.queryByLabelText("Build folder")).not.toBeInTheDocument();
  expect(screen.getByRole("link", { name: "App" })).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Deploy" }));
  expect(ask.mock.calls[0]![0]).toContain(".env and storage/ stay");
  expect(sent()).toBeUndefined();
  await userEvent.click(screen.getByRole("button", { name: "Deploy" }));
  expect(sent().url).toMatch(/\/sites\/7\/app\/deploy$/);
});

it("warns that Laravel's assets won't fit, and that migrations aren't rolled back", async () => {
  const ask = vi.spyOn(window, "confirm").mockReturnValue(false);
  const app = { repo: "https://github.com/a/b.git", can_roll_back: true, current: { commit: "abcdef1234567" }, previous: {} };
  renderPage({ build_memory_mb: 256 }, { kind: "laravel", php_version: "8.4", app });
  expect(await screen.findByText(/too little RAM now to build assets/)).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "Deploy" }));
  expect(ask.mock.calls[0]![0]).toContain("about 256 MB");
  await userEvent.click(screen.getByRole("button", { name: "Roll back" }));
  expect(ask.mock.calls[1]![0]).toContain("migrations aren't undone");
});
