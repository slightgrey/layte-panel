# Email alerts

Layte Panel can email you when something on the server breaks, and again when it's fixed.
Turn it on in **Settings → Email alerts**.

Layte doesn't run a mail server. It sends through an email service you already use: **Resend** (over HTTPS), or any **SMTP** server.

## What it checks

The panel checks the server every 5 minutes. It uses the same read-only checks as the dashboard.

| Alert | When you get an email |
|---|---|
| **Services** | An enabled service (nginx, PHP-FPM, MySQL/MariaDB, cron, ssh…) is stopped or failed for two checks in a row, so a restart doesn't trigger it. Also sent if `layte-agent` stops responding. |
| **Disk space** | A disk (`/`, and `/var` or `/home` if they're separate) is at or over the level you set (default 90%). |
| **SSL certificates** | A certificate has under 21 days left, or has expired. certbot renews 30 days before expiry, so under 21 days means renewal is failing. Checked hourly. |
| **Security updates** | Security updates are waiting. Checked daily, with the package list. |

- Several problems found in the same check go into **one** email.
- A problem that lasts is repeated **once a day**, not every 5 minutes.
- When it's fixed you get a **"resolved"** email.
- If sending fails (for example a wrong password), the panel tries again at the next check and logs the error (`journalctl -u layte`).

Alert addresses (up to 5) are set in Settings. They don't come from user profiles.

## Resend

1. Create an account at [resend.com](https://resend.com) and **verify your domain** (a few DNS records).
2. Go to **API Keys** → **Create API key**. "Sending access" is enough.
3. In Layte: **Send with: Resend (API)**, paste the key, and set **From** to an address on the verified domain (e.g. `alerts@yourdomain.com`).
4. Click **Send test email**.

Resend uses HTTPS (port 443), so it works even when your VPS host blocks the outgoing mail ports.

## SMTP

Pick a service under **Service** to fill in the host, port and security. Then enter the username and password.

| Service | Host | Port / security | Username / password |
|---|---|---|---|
| Resend | `smtp.resend.com` | 465 / TLS | `resend` / your API key |
| Brevo | `smtp-relay.brevo.com` | 587 / STARTTLS | your Brevo login / an SMTP key |
| Mailgun | `smtp.mailgun.org` (EU: `smtp.eu.mailgun.org`) | 587 / STARTTLS | the domain's SMTP user / password |
| SendGrid | `smtp.sendgrid.net` | 587 / STARTTLS | `apikey` / an API key |
| Postmark | `smtp.postmarkapp.com` | 587 / STARTTLS | server API token / the same token |
| Amazon SES | `email-smtp.<region>.amazonaws.com` | 587 / STARTTLS | SES SMTP credentials (not IAM access keys) |
| Gmail | `smtp.gmail.com` | 587 / STARTTLS | your address / an [app password](https://myaccount.google.com/apppasswords) |

- **STARTTLS** (port 587) and **TLS** (port 465) always verify the server's certificate.
- **None** (no encryption) is only allowed to `localhost`, e.g. a local Postfix relay.
- Many VPS hosts block port 25, and some block 465 and 587 too. If the test email times out, ask your host or use Resend.

## Security

- The SMTP password and the Resend API key are encrypted at rest (AES-256-GCM with `/etc/layte/secret.key`).
- The panel never shows them again; leave the field blank to keep the saved one.
- They never appear in logs or the audit log. The audit log records that settings changed, and whether a secret was replaced.
- Only admins can see or change these settings. Test emails are limited to 3 a minute.

## The Let's Encrypt email

The email you enter when issuing a certificate is your **Let's Encrypt account** address. Let's Encrypt stopped sending expiry reminder emails in June 2025. Use the SSL alert above instead.
