import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { Site } from "@/api/types";
import { LaravelAdminCard } from "./LaravelAdminCard";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
afterEach(() => vi.restoreAllMocks());

function renderCard(filament: boolean, answer: Response = json({})) {
  const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => (init?.method === "POST" ? answer : json({ filament })));
  const site = { id: 7, domain: "app.example.com", status: "active", kind: "laravel", managed: true } as Site;
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <LaravelAdminCard site={site} />
    </QueryClientProvider>,
  );
  return fetchSpy;
}

async function submit() {
  await userEvent.type(await screen.findByLabelText("Name"), "Ann");
  await userEvent.type(screen.getByLabelText("Email"), "ann@example.com");
  await userEvent.click(screen.getByRole("button", { name: "Create admin user" }));
}

it("explains Filament when the project doesn't have it", async () => {
  renderCard(false);
  expect(await screen.findByRole("link", { name: "Filament" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Create admin user" })).not.toBeInTheDocument();
});

it("creates an admin user and shows the password once", async () => {
  const url = "https://app.example.com/admin/login";
  const fetchSpy = renderCard(true, json({ allowed: true, url, model_file: "app/Models/User.php", secrets: { admin_email: "ann@example.com", admin_password: "s3cret" } }, 201));
  await submit();
  expect(await screen.findByText("s3cret")).toBeInTheDocument();
  expect(screen.getByRole("link", { name: /Sign in at/ })).toHaveAttribute("href", url);
  expect(screen.queryByText(/canAccessPanel/)).not.toBeInTheDocument();
  const post = fetchSpy.mock.calls.find(([, init]) => init?.method === "POST");
  expect(JSON.parse(String(post?.[1]?.body))).toEqual({ name: "Ann", email: "ann@example.com" });

  await userEvent.click(screen.getByRole("button", { name: "I've saved them" }));
  expect(screen.queryByText("s3cret")).not.toBeInTheDocument();
  expect(screen.getByLabelText("Email")).toHaveValue("");
});

it("warns when the project won't let the new user in", async () => {
  renderCard(true, json({ allowed: false, url: "", model_file: "app/Models/User.php", secrets: { admin_password: "s3cret" } }, 201));
  await submit();
  expect(await screen.findByText(/doesn't let them in/)).toBeInTheDocument();
});

it("shows why the user couldn't be created", async () => {
  renderCard(true, json({ error: { code: "user_exists", message: "a user with this email address already exists" } }, 409));
  await submit();
  expect(await screen.findByText(/already exists/)).toBeInTheDocument();
  expect(screen.getByLabelText("Email")).toHaveValue("ann@example.com");
});
