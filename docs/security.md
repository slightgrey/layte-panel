# Security model

## Architecture
```
Browser ── HTTPS ──▶ nginx (TLS, optional IP allowlist) ──▶ layte serve  (user: layte, no privileges)
                                                                 │  JSON over /run/layte/agent.sock (0660, group layte)
                                                                 ▼
                                                           layte agent  (root, fixed list of actions)
                                                                 │  exec with argument lists, never a shell
                                                                 ▼
                                           nginx · php-fpm · mysql · certbot · cron · ufw · files
```

**The web-facing process has no privileges.**
- `layte serve` runs as `layte`, with a tight systemd sandbox: read-only system, no capabilities.
- It can't change anything on the server itself. It can only ask the agent to run one of its named actions, such as `nginx.vhost_write` or `db.create`.
- There is no "run this command" action.

**The agent trusts nothing.**
- Every request goes into a typed struct that rejects unknown fields, and is validated again even though the panel already checked it:
  - domains: IDN normalisation and a strict label regex
  - usernames: `^[a-z][a-z0-9_-]{2,31}$`
  - PHP versions: only installed ones
- Programs are started by absolute path with argument lists, with a clean environment and timeouts.
- The socket only accepts root or members of the `layte` group (file mode plus a kernel `SO_PEERCRED` check).

## What Layte Panel will and won't touch
- **Ownership marker:** every file it writes starts with `# Managed by Layte Panel` (`;` for PHP-FPM pools). It refuses to overwrite or delete files without that marker, so hand-written and Certbot-managed configs are safe.
- **Safe config changes:** each change is backed up, written atomically, then checked with `nginx -t` / `php-fpm -t`. On failure the old file is restored and the service keeps running.
- **Imported sites are read-only:** sites found on the server can be viewed and their files downloaded, but nothing is changed.
- **Unprivileged site work:** site files are handled by a helper process (`layte fsop`) running **as the site's own Linux user**, jailed to the site folder with `os.Root`. WP-CLI and cron jobs also run as the site user, never as root.
- **Node.js apps and their builds** run as the site's user in a systemd sandbox: no new privileges, no capabilities, a read-only system, only the site's own folder visible, and a RAM limit. The start command is a script name or a file, checked by the agent and never passed to a shell. Apps listen on 127.0.0.1; like any local program, another site's app or PHP can connect to that port, so an app must not trust a request just because it comes from the server itself.
- **Git deploys** run git in the same sandbox, and so do Composer and the migrations of a Laravel site. Only `https://` and `git@` addresses are accepted, and git is told to use no other protocol. A server's SSH host key is remembered on the first connection.
- **nginx stays inside the site:** in the configs Layte writes, nginx doesn't follow a link to a file that belongs to another user, and it keeps its own logs in `/var/log/nginx/`, not in the site's folder. Two consequences:
  - A link that **root** made in a site's web root, to files of the site's user, isn't followed either. Give the link itself to the site's user: `chown -h <user>:<user> <link>`.
  - **nginx configs that are still yours** (imported sites, and adopted sites whose nginx config Layte doesn't manage) aren't changed. If people you don't fully trust can write to those sites' folders, keep `access_log` and `error_log` out of folders they own, and add `disable_symlinks if_not_owner from=$document_root;` to the `server` block.

## Object cache (Redis)
Each WordPress site with the object cache on gets **its own Redis**, run by systemd (`layte-redis@<user>.service`) as the site's own user:
- it listens only on a Unix socket, `/run/layte-redis/<user>/redis.sock`, in a folder only that user can open, with no TCP port, so other sites and other local users can't connect;
- it saves nothing to disk and has a memory cap (32 MB, least recently used keys are evicted);
- Redis's shared default instance (`127.0.0.1:6379`, no password) isn't used: when Layte installs Redis, it stops and disables it.

WordPress uses it through Layte's own object cache, no third-party plugin: a small `wp-content/object-cache.php` drop-in that loads the cache code from `wp-content/mu-plugins/layte-object-cache/`, plus a settings page (Settings → Object Cache) to flush it or disable it for a while. `wp-config.php` gets the socket path and a key prefix (`LAYTE_REDIS_SOCKET`, `LAYTE_REDIS_PREFIX`). If Redis can't be reached, or the cache is disabled in WordPress, the site keeps working with WordPress's normal per-request cache, and transients stay in the database. Turning it on is undone if the site answers differently afterwards.

## Sites that share a Linux user
A site login's main site and its subdomain sites run as one Linux user (see [site-accounts.md](site-accounts.md)). Each site's PHP is still kept apart:
- `open_basedir` limits PHP's file functions to the site's own folder, and each site has its own `tmp/` and session folder;
- PHP's **shell functions** (`exec`, `passthru`, `shell_exec`, `system`, `proc_open`, `popen`) are disabled on a site login's sites, because a program started by PHP isn't bound by `open_basedir`. An admin can allow them per site (Overview → PHP shell functions), for example for an image optimiser plugin.

Cron jobs and the SFTP login belong to the whole login, so they reach all of its sites by design.

## SFTP logins
Per-site SFTP (see [sftp.md](sftp.md)) uses Layte's own sshd drop-in, `/etc/ssh/sshd_config.d/zz-layte-sftp.conf`, which applies only to members of the `layte-sftp` group (site users Layte created or adopted; never sudo users or system accounts):
- chrooted to `/srv/layte-sftp/<user>`, which contains only the site folder (a bind mount);
- `internal-sftp` only: no shell, no TCP/agent/X11 forwarding, no tunnels, no terminal;
- keys come from a root-owned file, `/etc/ssh/layte-sftp/<user>`, so a site can't add its own;
- password login only for members of `layte-sftp-password`, with a generated password that's shown once and never stored.

The main `sshd_config` and every other login are untouched. Every change is checked with `sshd -t`, and sshd is reloaded (never restarted), so open sessions stay up.

## Logins
- **Setup links:** new site logins and password resets get a one-time link (a 32-byte random token; only its hash is stored, it expires after 72 hours, and issuing a new one cancels the old one) instead of a generated password, so the user's password is never seen by anyone else.
- **Roles:** admins see everything. Site logins (see [site-accounts.md](site-accounts.md)) only reach their own site and its subdomains. Every API route is admin-only unless it is explicitly opened to site logins, and a test checks that list. Other sites' ids answer 404.
- **Passwords:** hashed with argon2id (OWASP parameters).
- **Site names:** a new site can't take a name that the panel is reached by, or that any nginx config on the server already serves (exact names, wildcards and regex names). nginx would otherwise send that traffic, the panel's address included, to the new site.
- **Login as:** an admin can view the panel as a site login. It is a mark on the admin's own session, so the login's password, 2FA and sessions aren't used or changed, and the server applies that login's rights to every request. Another admin can't be viewed. The view ends if the login is deleted or the admin loses that role. The CSRF token changes in both directions, so a tab left open from before can't act as the wrong person.
- **Account page** (gear icon, top right): anyone signed in can change their own password or move 2FA to a new device, and both need the current password. Wrong answers count towards the lockout. Either change signs out every other session. You can also see your sessions and sign out the others.
- **2FA:** TOTP is mandatory. Codes can't be reused.
- **Brute force:** 5 failed attempts lock the account for 15 minutes, and each IP is rate-limited on the login endpoints.
- **Sessions:** cookies are `HttpOnly`, `Secure` and `SameSite=Strict`. The token changes after 2FA. Sessions end after 30 minutes idle or 12 hours in total.
- **CSRF:** every state-changing request needs a per-session token and a matching `Origin`.

## Secrets
- **Generated passwords** (databases, WordPress admin):
  - Shown **once**, then wiped from memory.
  - Never stored in SQLite, logs or command lines; they're passed to `mysql` and WP-CLI on stdin.
- **Variables of Node.js apps** are in `/etc/layte/node/<domain>.env` (root only). The panel can replace or delete them, never show them. They aren't in SQLite, the logs or the audit log.
- **Deploy keys** are in `/etc/layte/deploy/<domain>` (root only). Only the public half is ever shown, and only the site's git process can read the private one while it fetches.
- **Encryption at rest:** 2FA secrets, and the SMTP password or Resend API key for [email alerts](alerts.md), are encrypted with AES-256-GCM using `/etc/layte/secret.key`. The email secrets are never shown again after saving.
- **API keys:** only their SHA-256 hash is stored, and keys are read-only.

## Audit log
Every change made through the agent (who, what, arguments with secrets redacted, result) is written to the audit log in `/var/lib/layte/layte.db`, as are API key creation and revocation changes to the email alert settings, and an admin starting and ending **Login as**. While an admin views the panel as a site login, each entry names both. Read-only actions are logged to the journal (`journalctl -u layte-agent`).

## Updates of Layte Panel
An admin can update the panel from **Settings**. The unprivileged web process can only ask for it; the root agent looks up the latest release itself, and refuses anything that isn't newer than the installed version, so neither a file nor an older version can be pushed through the panel. The download comes from GitHub over HTTPS and must match the SHA-256 in the release's `checksums.txt`. That is the same trust as running the installer, except that the installer also verifies the release's cosign signature when `cosign` is installed. See [upgrade.md](upgrade.md).

## Recommended hardening
- **Restrict the panel:** use `--allow-ip` (or edit `allow` lines in `layte-panel.conf`) so only your IPs can reach it, or skip the domain and use an SSH tunnel.
- **SSH:** use key-only logins (`PasswordAuthentication no`) and block brute-force attempts. On a small server, **sshguard** (`apt install sshguard`) is a good fit: it uses a few MB of memory and blocks IPs after repeated failures, longer for repeat offenders. Also `ufw limit OpenSSH` rate-limits new SSH connections (Layte's firewall page counts this as SSH still open). Don't put a dynamic home IP on its allowlist; key logins never count as failures.
- **Firewall:** keep ufw on. The Security page won't let you remove the rules for SSH, 80 or 443.
- **Sites behind Cloudflare's proxy:** turn on **Behind Cloudflare** on the Security page, so nginx, PHP and WordPress see real visitor IPs (logs and login lockouts depend on them). It writes `/etc/nginx/conf.d/layte-cloudflare-realip.conf`, which trusts the `CF-Connecting-IP` header only on requests from Cloudflare's address ranges, so direct visitors can't fake an IP. The list ships with each release; after an upgrade, the page offers to update it.
- **Keep the panel off the CDN:** point the panel's domain straight at the server (Cloudflare "DNS only"), not through a proxy.
- **Backups:** back up `/etc/layte/secret.key` and the database (see [upgrade.md](upgrade.md)).

## Reporting a vulnerability
Please don't open a public issue. Use GitHub's **private vulnerability reporting** on the repository (Security → Report a vulnerability).
