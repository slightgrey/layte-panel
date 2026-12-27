import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AlertSettings } from "@/api/types";
import { SettingsPage } from "./Settings";

const saved: AlertSettings = {
  enabled: false,
  provider: "smtp",
  smtp_host: "",
  smtp_port: 587,
  smtp_security: "starttls",
  smtp_username: "",
  from: "",
  to: [],
  ssl: true,
  services: true,
  disk: true,
  disk_percent: 90,
  updates: true,
  has_smtp_password: false,
  has_resend_api_key: false,
};

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

// The page also shows the panel update card, which has its own tests.
const panelUpdate = { current: "0.1.49", supported: true, latest: null, checked_at: null, available: false, last: null };
const isPanelUpdate = (url: unknown) => String(url).endsWith("/settings/panel-update");

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <SettingsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const bodyOf = (call: unknown[]) => JSON.parse((call[1] as RequestInit).body as string);

afterEach(() => vi.restoreAllMocks());

describe("SettingsPage", () => {
  it("saves Resend settings with the API key", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (url, init) => {
      if (isPanelUpdate(url)) return json(200, panelUpdate);
      if (init?.method === "PUT") return json(200, { ...saved, ...JSON.parse(init.body as string), has_resend_api_key: true });
      return json(200, saved);
    });
    renderPage();

    await userEvent.click(await screen.findByLabelText("Send email alerts"));
    await userEvent.selectOptions(screen.getByLabelText("Send with"), "resend");
    await userEvent.type(screen.getByLabelText("Resend API key"), "re_abc");
    await userEvent.type(screen.getByLabelText("From address"), "alerts@example.com");
    await userEvent.type(screen.getByLabelText("Send alerts to"), "a@example.com, b@example.com");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const put = fetchSpy.mock.calls.find((c) => (c[1] as RequestInit | undefined)?.method === "PUT")!;
    expect(put[0]).toBe("/api/v1/settings/alerts");
    expect(bodyOf(put)).toMatchObject({
      enabled: true,
      provider: "resend",
      resend_api_key: "re_abc",
      from: "alerts@example.com",
      to: ["a@example.com", "b@example.com"],
    });
    expect(bodyOf(put)).not.toHaveProperty("has_resend_api_key");
    // The key field is cleared and shows the saved state.
    expect(screen.getByLabelText("Resend API key")).toHaveValue("");
    expect(screen.getByLabelText("Resend API key")).toHaveAttribute("placeholder", "unchanged");
  });

  it("fills SMTP details from a preset", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (url) => json(200, isPanelUpdate(url) ? panelUpdate : saved));
    renderPage();
    await userEvent.selectOptions(await screen.findByLabelText("Service"), "SendGrid");
    expect(screen.getByLabelText("SMTP host")).toHaveValue("smtp.sendgrid.net");
    expect(screen.getByLabelText("Port")).toHaveValue(587);
    expect(screen.getByLabelText("Username")).toHaveValue("apikey");
  });

  it("shows why a test email failed", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (url) =>
      String(url).endsWith("/test")
        ? json(502, { error: { code: "mail_failed", message: "smtp login: 535 Authentication failed" } })
        : json(200, isPanelUpdate(url) ? panelUpdate : saved),
    );
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: /Send test email/ }));
    expect(await screen.findByText(/535 Authentication failed/)).toBeInTheDocument();
  });
});
