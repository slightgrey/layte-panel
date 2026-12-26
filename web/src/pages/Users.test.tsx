import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { expect, it, vi } from "vitest";
import { usersKey } from "@/api/users";
import { openPage } from "@/lib/openPage";
import { UsersPage } from "./Users";

vi.mock("@/lib/openPage", () => ({ openPage: vi.fn() }));

it("logs in as a site login from its row", async () => {
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async () => new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } }));
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  qc.setQueryData(usersKey, {
    users: [
      { id: 1, username: "boss", role: "admin" },
      { id: 7, username: "client", role: "site", site_id: 5, site_domain: "example.com", subdomains: 0, max_subdomains: 5, totp_set_up: true },
    ],
  });
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <UsersPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  // Admins have no such button.
  expect(screen.getAllByRole("button", { name: /Login as/ })).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "Login as client" }));
  await waitFor(() => expect(openPage).toHaveBeenCalledWith("/sites"));
  expect(fetch).toHaveBeenCalledWith("/api/v1/users/7/login-as", expect.objectContaining({ method: "POST" }));
  // The row didn't open too.
  expect(screen.queryByText("Reset 2FA")).not.toBeInTheDocument();
});
