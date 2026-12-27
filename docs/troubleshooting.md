# Troubleshooting

**Logs first:**
```bash
journalctl -u layte -u layte-agent -e        # recent
journalctl -u layte -u layte-agent -f        # follow
systemctl status layte layte-agent
```

### "Cannot reach layte-agent" banner
The panel is running but the root helper isn't.
```bash
sudo systemctl restart layte-agent && journalctl -u layte-agent -e
```
The socket is `/run/layte/agent.sock`. It is created by the agent and owned by group `layte`.

### Login doesn't stick / "missing or invalid CSRF token"
Session cookies are `Secure`, so the panel must be opened over **HTTPS**, or via `http://localhost` through an SSH tunnel. Opening it over plain `http://<ip>` doesn't work.

If you use your own nginx in front, make sure it passes `Host` and `X-Forwarded-For` (see `deploy/nginx-proxy.conf.example`).

### Locked out of the panel
- **Account locked:** after 5 failed attempts the account is locked for 15 minutes. To clear it now, run `sudo -u layte layte admin reset-password --username NAME`.
- **Lost 2FA device:** run `sudo -u layte layte admin reset-2fa --username NAME`.

### Creating a site failed
The job shows which step failed, and every completed step has already been rolled back. Common causes:
- **`nginx -t` failed:** the job shows nginx's own message. Often a broken *other* config file is the cause; check `sudo nginx -t`.
- **"Linux user … already exists":** choose another username in the form.
- **Database errors:** check that MySQL/MariaDB is running and root can log in over the socket: `sudo mysql -e 'select 1'`.
- **WordPress install:** the server needs outbound HTTPS to github.com (for WP-CLI) and wordpress.org.

### HTTPS (Let's Encrypt) failed
Every domain and alias must already resolve to this server, and port 80 must be open. Test with `curl -I http://example.com/.well-known/acme-challenge/test` from another machine; a 404 from nginx is fine.

### A certificate shows "expiring"
certbot renews 30 days before expiry, so under 21 days means renewal is failing. Run `sudo certbot renew --dry-run` to see why.

### Give an adopted site's nginx config back to yourself
After **Let Layte manage nginx**, your original config is kept: as `<file>.layte-orig` (in `conf.d/`, or in
`sites-available/` if it was a file in `sites-enabled/`), or untouched in `sites-available/` if only its
`sites-enabled/` link was removed. To go back by hand:

1. Remove Layte's vhost: `/etc/nginx/conf.d/layte-<domain>.conf`, or
   `/etc/nginx/sites-enabled/layte-<domain>.conf` and `/etc/nginx/sites-available/layte-<domain>.conf`.
2. Put yours back (rename the `.layte-orig` file, or recreate the `sites-enabled/` link).
3. `nginx -t && systemctl reload nginx`.

The site's PHP pool is then Layte's standard pool (`/etc/php/<v>/fpm/pool.d/layte-<domain>.conf`); point your config's
`fastcgi_pass` at its socket, or restore the pool from before the adoption (`<pool>.layte-orig`).

### Layte couldn't switch a taken-over site to its own certificate
A site with HTTPS keeps its existing certbot certificate when Layte takes over its nginx config. Layte then
asks Let's Encrypt for a `layte-<domain>` certificate through its own config (which always serves
`/.well-known/acme-challenge/`) and switches to it. If that fails, the site keeps working with its old
certificate; retry with **Switch to a Layte certificate** on the SSL tab. Common causes: DNS doesn't point to
this server, or a CDN/proxy doesn't pass `/.well-known/acme-challenge/` through.

A site with HTTPS that doesn't use a certbot certificate gets the Layte certificate *before* the takeover,
through your current config; there, a rule such as `location ~ /\. { deny all; }` without an exception for
`/.well-known/` makes it fail (nothing is changed).

### Blocked by sshguard
sshguard blocks IPs after failed SSH logins (longer for repeat offenders, permanently after many). If your own IP got blocked (for example after several wrong passwords from a new network):
1. Log in from another network, or use your provider's web console.
2. Remove your IP from `/var/lib/sshguard/enemies` (the permanent list), if it's there.
3. `sudo systemctl restart sshguard` (this also clears the temporary blocks).

Successful key logins never count as failures, so key users aren't affected. Don't put a dynamic IP on `/etc/sshguard/whitelist`.

### An update of Layte Panel failed
**Settings → Layte Panel updates** shows the reason; the full log is `sudo journalctl -u layte-self-update`. Normally the previous version is already back. If the panel doesn't answer at all, run the installer with the version you had before, `--version vX.Y.Z` (see [upgrade.md](upgrade.md)): it reinstalls the program and keeps your data. Without `--version` it would install the latest release, the one that just failed. The database from before the update is `/usr/local/lib/layte/update/previous/layte.db`.

### Everything else
Run `layte version` and include its output, plus the relevant journal lines, in a GitHub issue.
