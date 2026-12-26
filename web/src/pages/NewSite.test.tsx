import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import { meKey } from "@/api/auth";
import { NewSitePage } from "./NewSite";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

/** Renders the form; sent() is the body of the last POST /sites. */
function renderForm(versions = ["8.2", "8.3"]) {
  const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (url, init) => {
    if (init?.method === "POST") return json({ job_id: "j", site_id: 1 }, 202);
    return json(String(url).includes("/php/versions") ? { versions } : {});
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(meKey, { user: { id: 1, username: "admin", role: "admin" }, csrf_token: "t" });
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <NewSitePage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return () => {
    const call = fetchSpy.mock.calls.filter(([, init]) => init?.method === "POST").at(-1);
    return call && JSON.parse(call[1]!.body as string);
  };
}

describe("NewSitePage", () => {
  it("creates a WordPress site by default", async () => {
    const sent = renderForm();
    await screen.findByRole("option", { name: "PHP 8.3" });
    await userEvent.type(screen.getByLabelText("Domain"), "example.com");
    await userEvent.type(screen.getByLabelText("Admin username"), "owner");
    await userEvent.type(screen.getByLabelText("Admin email"), "owner@example.com");
    await userEvent.click(screen.getByRole("button", { name: "Create site" }));
    expect(sent()).toMatchObject({ domain: "example.com", kind: "php", php_version: "8.3", create_db: true, wordpress: { title: "example.com", admin_user: "owner" } });
  });

  it("creates a plain PHP site without a database", async () => {
    const sent = renderForm();
    await screen.findByRole("option", { name: "PHP 8.3" });
    await userEvent.click(screen.getByRole("radio", { name: /^PHP/ }));
    await userEvent.type(screen.getByLabelText("Domain"), "example.com");
    await userEvent.click(screen.getByRole("checkbox", { name: /MySQL database/ }));
    await userEvent.click(screen.getByRole("button", { name: "Create site" }));
    expect(sent()).toMatchObject({ kind: "php", create_db: false });
    expect(sent()).not.toHaveProperty("wordpress");
  });

  it("creates a Laravel site, on PHP versions that run it", async () => {
    const sent = renderForm();
    await screen.findByRole("option", { name: "PHP 8.2" });
    await userEvent.click(screen.getByRole("radio", { name: /^Laravel/ }));
    expect(screen.queryByRole("option", { name: "PHP 8.2" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Admin username")).not.toBeInTheDocument();
    await userEvent.type(screen.getByLabelText("Domain"), "example.com");
    await userEvent.click(screen.getByRole("button", { name: "Create site" }));
    expect(sent()).toMatchObject({ kind: "laravel", php_version: "8.3", create_db: true });
  });

  it("says so when no PHP version runs Laravel", async () => {
    renderForm(["8.1", "8.2"]);
    await screen.findByRole("option", { name: "PHP 8.2" });
    await userEvent.click(screen.getByRole("radio", { name: /^Laravel/ }));
    expect(screen.getByText(/needs PHP 8.3 or newer, and/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create site" })).toBeDisabled();
  });
});
