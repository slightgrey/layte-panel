import { BellRing, Check, Mail } from "lucide-react";
import { type FormEvent, useState } from "react";
import { useAlertSettings, useSaveAlertSettings, useTestAlertEmail } from "@/api/settings";
import type { AlertSettings, AlertSettingsInput } from "@/api/types";
import { PanelUpdateCard } from "@/components/PanelUpdateCard";
import { Spinner } from "@/components/Spinner";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox, Field, Select } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { FormError } from "./AuthShell";

/** Server-wide settings: updating the panel itself, and email alerts. */
export function SettingsPage() {
  const settings = useAlertSettings();
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div>
        <h1 className="text-2xl font-bold tracking-tight">Settings</h1>
        <p className="text-sm text-muted-foreground">Settings for the whole server.</p>
      </div>
      <PanelUpdateCard />
      {settings.isPending ? (
        <Spinner />
      ) : settings.error ? (
        <p className="text-sm text-destructive">{settings.error.message}</p>
      ) : (
        <AlertsCard saved={settings.data} />
      )}
    </div>
  );
}

interface Preset {
  name: string;
  host: string;
  port: number;
  security: AlertSettings["smtp_security"];
  username?: string;
  hint: string;
}

/** SMTP presets: they only fill in the connection fields. */
const smtpPresets: Preset[] = [
  { name: "Resend", host: "smtp.resend.com", port: 465, security: "tls", username: "resend", hint: "Password: your Resend API key." },
  { name: "Brevo", host: "smtp-relay.brevo.com", port: 587, security: "starttls", hint: "Login and SMTP key from Brevo → SMTP & API." },
  { name: "Mailgun", host: "smtp.mailgun.org", port: 587, security: "starttls", hint: "SMTP user and password from your Mailgun domain (EU: smtp.eu.mailgun.org)." },
  { name: "SendGrid", host: "smtp.sendgrid.net", port: 587, security: "starttls", username: "apikey", hint: "Password: a SendGrid API key." },
  { name: "Postmark", host: "smtp.postmarkapp.com", port: 587, security: "starttls", hint: "Username and password: your Postmark server API token." },
  { name: "Amazon SES", host: "email-smtp.us-east-1.amazonaws.com", port: 587, security: "starttls", hint: "Change the region in the host; use SES SMTP credentials (not IAM keys)." },
  { name: "Gmail", host: "smtp.gmail.com", port: 587, security: "starttls", hint: "Username: your Gmail address. Password: an app password (needs 2-Step Verification)." },
];

const splitAddresses = (s: string) =>
  s
    .split(/[\s,;]+/)
    .map((a) => a.trim())
    .filter(Boolean);

function AlertsCard({ saved }: { saved: AlertSettings }) {
  const save = useSaveAlertSettings();
  const test = useTestAlertEmail();
  const [f, setF] = useState<AlertSettings>(saved);
  const [to, setTo] = useState(saved.to.join(", "));
  const [password, setPassword] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [preset, setPreset] = useState(() => smtpPresets.find((p) => p.host === saved.smtp_host)?.name ?? "");
  const set = <K extends keyof AlertSettings>(k: K, v: AlertSettings[K]) => setF((x) => ({ ...x, [k]: v }));

  const form = (): AlertSettingsInput => {
    const { has_smtp_password: _p, has_resend_api_key: _k, ...rest } = f;
    return { ...rest, to: splitAddresses(to), smtp_password: password, resend_api_key: apiKey };
  };
  const choosePreset = (name: string) => {
    setPreset(name);
    const p = smtpPresets.find((x) => x.name === name);
    if (p) setF((x) => ({ ...x, smtp_host: p.host, smtp_port: p.port, smtp_security: p.security, smtp_username: p.username ?? x.smtp_username }));
  };
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    test.reset();
    save.mutate(form(), {
      onSuccess: (r) => {
        setF(r);
        setPassword("");
        setApiKey("");
      },
    });
  };
  const hint = smtpPresets.find((p) => p.name === preset)?.hint;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <BellRing className="size-4" /> Email alerts
        </CardTitle>
      </CardHeader>
      <CardContent>
        <form className="flex flex-col gap-5" onSubmit={onSubmit}>
          <p className="text-sm text-muted-foreground">
            Layte Panel checks the server every 5 minutes and emails you when something breaks, and again when it's fixed.
            A problem that lasts is repeated once a day.
          </p>
          <Checkbox label="Send email alerts" checked={f.enabled} onChange={(e) => set("enabled", e.target.checked)} />

          <fieldset className="flex flex-col gap-3">
            <legend className="mb-2 text-sm font-medium">Alert me about</legend>
            <Checkbox label="Services" description="nginx, PHP-FPM, MySQL/MariaDB or another enabled service stopped or failed." checked={f.services} onChange={(e) => set("services", e.target.checked)} />
            <div className="flex flex-wrap items-center gap-3">
              <Checkbox label="Disk space" description="A disk is this full or more:" checked={f.disk} onChange={(e) => set("disk", e.target.checked)} />
              <Input aria-label="Disk alert level (%)" type="number" min={50} max={99} className="w-20" value={f.disk_percent} disabled={!f.disk} onChange={(e) => set("disk_percent", Number(e.target.value))} />
              <span className="text-sm text-muted-foreground">%</span>
            </div>
            <Checkbox label="SSL certificates" description="Expiring in under 21 days (so renewal is failing), or expired." checked={f.ssl} onChange={(e) => set("ssl", e.target.checked)} />
            <Checkbox label="Security updates" description="A daily reminder while security updates are waiting." checked={f.updates} onChange={(e) => set("updates", e.target.checked)} />
          </fieldset>

          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Send alerts to" htmlFor="al-to" hint="Up to 5 addresses, separated by commas.">
              <Input id="al-to" value={to} onChange={(e) => setTo(e.target.value)} placeholder="you@example.com" />
            </Field>
            <Field label="From address" htmlFor="al-from" hint="Must be allowed by your email service (e.g. a verified domain).">
              <Input id="al-from" type="email" value={f.from} onChange={(e) => set("from", e.target.value)} placeholder="alerts@yourdomain.com" />
            </Field>
          </div>

          <Field label="Send with" htmlFor="al-provider">
            <Select id="al-provider" className="max-w-sm" value={f.provider} onChange={(e) => set("provider", e.target.value as AlertSettings["provider"])}>
              <option value="resend">Resend (API)</option>
              <option value="smtp">SMTP server</option>
            </Select>
          </Field>

          {f.provider === "resend" ? (
            <Field
              label="Resend API key"
              htmlFor="al-key"
              hint={
                <>
                  Create one at resend.com → API Keys (sending access is enough). Uses HTTPS, so it works even if your host
                  blocks mail ports. {f.has_resend_api_key && "Leave blank to keep the saved key."}
                </>
              }
            >
              <Input id="al-key" type="password" autoComplete="off" className="max-w-sm font-mono" value={apiKey} onChange={(e) => setApiKey(e.target.value)} placeholder={f.has_resend_api_key ? "unchanged" : "re_…"} />
            </Field>
          ) : (
            <div className="flex flex-col gap-4">
              <Field label="Service" htmlFor="al-preset" hint={hint ?? "Fills in the server details below."}>
                <Select id="al-preset" className="max-w-sm" value={preset} onChange={(e) => choosePreset(e.target.value)}>
                  <option value="">Custom</option>
                  {smtpPresets.map((p) => (
                    <option key={p.name} value={p.name}>
                      {p.name}
                    </option>
                  ))}
                </Select>
              </Field>
              <div className="grid gap-4 sm:grid-cols-[1fr_7rem_10rem]">
                <Field label="SMTP host" htmlFor="al-host">
                  <Input id="al-host" className="font-mono" value={f.smtp_host} onChange={(e) => set("smtp_host", e.target.value)} placeholder="smtp.example.com" />
                </Field>
                <Field label="Port" htmlFor="al-port">
                  <Input id="al-port" type="number" min={1} max={65535} value={f.smtp_port} onChange={(e) => set("smtp_port", Number(e.target.value))} />
                </Field>
                <Field label="Security" htmlFor="al-sec">
                  <Select id="al-sec" value={f.smtp_security} onChange={(e) => set("smtp_security", e.target.value as AlertSettings["smtp_security"])}>
                    <option value="starttls">STARTTLS</option>
                    <option value="tls">TLS</option>
                    <option value="none">None (localhost)</option>
                  </Select>
                </Field>
              </div>
              <div className="grid gap-4 sm:grid-cols-2">
                <Field label="Username" htmlFor="al-user" hint="Leave blank if the server needs no login.">
                  <Input id="al-user" autoComplete="off" value={f.smtp_username} onChange={(e) => set("smtp_username", e.target.value)} />
                </Field>
                <Field label="Password" htmlFor="al-pass" hint={f.has_smtp_password ? "Leave blank to keep the saved password." : undefined}>
                  <Input id="al-pass" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder={f.has_smtp_password ? "unchanged" : ""} />
                </Field>
              </div>
            </div>
          )}

          <FormError message={save.error?.message ?? test.error?.message} />
          <div className="flex flex-wrap items-center gap-3">
            <Button type="submit" disabled={save.isPending}>
              Save
            </Button>
            <Button
              type="button"
              variant="outline"
              disabled={test.isPending}
              onClick={() => {
                save.reset();
                test.mutate(form());
              }}
            >
              <Mail className="size-4" /> {test.isPending ? "Sending…" : "Send test email"}
            </Button>
            {save.isSuccess && (
              <span className="inline-flex items-center gap-1 text-sm text-success" role="status">
                <Check className="size-4" /> Saved
              </span>
            )}
            {test.isSuccess && (
              <span className="inline-flex items-center gap-1 text-sm text-success" role="status">
                <Check className="size-4" /> Test email sent to {test.data.to.join(", ")}
              </span>
            )}
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
