# Upgrading, backups and uninstalling

## Upgrade
### From the panel
**Settings → Layte Panel updates**: press **Check for updates**, then **Update to vX.Y.Z** if there is a newer version. Only admins can do this. As a precaution, connect to the server with SSH first and leave that terminal open: in the worst case, if the panel doesn't come back, you can check and repair it from there. The panel contacts GitHub only when you press one of these buttons.

What happens:
1. The release is downloaded from GitHub over HTTPS and its SHA-256 is checked. Only the latest release can be installed, and only if it is newer than yours.
2. The installed version, its systemd units and the panel's database are copied to `/usr/local/lib/layte/update/previous` (only root can read it).
3. The new version is installed and both services restart. The panel is away for a few seconds; your sites keep running.
4. If the new version doesn't answer within 90 seconds, the previous one is put back, together with its database. The panel is away for that time; your sites aren't.

It won't start while a job is running (creating a site, a deploy). Keep the page open while it runs: if the panel doesn't come back within 3 minutes, the card shows how to recover over SSH. The card also shows how the last update ended; details are in `sudo journalctl -u layte-self-update`.

This needs a panel that was set up by the installer and has this card. To get the first version that has it, use the installer once.

### With the installer
Run it again:
```bash
curl -fsSL https://raw.githubusercontent.com/slightgrey/layte-panel/main/deploy/install.sh | sudo bash
```
It replaces the binary and the systemd units, then restarts both services. Database migrations run automatically on start. Unlike an update from the panel, it doesn't go back by itself if something fails.

Both ways keep:
- `/etc/layte/config.toml`
- `/etc/layte/secret.key`
- the database
- your sites

Some versions change the nginx config of the sites Layte Panel configures. The new config is then written once, right after the upgrade, one site at a time: each is checked with `nginx -t`, and a site whose check fails keeps its old config. Changes made by hand in those files (`layte-<domain>.conf`) are lost, as they are whenever you change a setting of the site. If a site couldn't be updated, `journalctl -u layte` says why, and Layte Panel tries again the next time it starts.

To move to a specific version (including rolling back), use `--version vX.Y.Z`.

Releases are listed at <https://github.com/slightgrey/layte-panel/releases>.

## Backups
Layte Panel's own state is two files:
```bash
# consistent copy while running (needs: apt install sqlite3)
sudo sqlite3 /var/lib/layte/layte.db ".backup '/root/layte-$(date +%F).db'"
# or without sqlite3: stop the panel for a moment (sites keep running)
sudo systemctl stop layte && sudo cp /var/lib/layte/layte.db /root/layte-$(date +%F).db && sudo systemctl start layte

sudo cp /etc/layte/secret.key /root/layte-secret.key
```
- **Without `secret.key`**, every admin has to re-enroll 2FA (`layte admin reset-2fa`).
- **Your sites are not in these files.** Back them up separately: `/home/<user>/<domain>`, the MySQL databases (`mysqldump`) and `/etc/letsencrypt`.

## Uninstall
This removes the panel and keeps your sites running:
```bash
sudo systemctl disable --now layte layte-agent
sudo rm /etc/systemd/system/layte.service /etc/systemd/system/layte-agent.service
sudo systemctl daemon-reload
sudo rm -rf /usr/local/lib/layte/update
sudo rm -f /usr/local/bin/layte /etc/nginx/sites-enabled/layte-panel.conf /etc/nginx/sites-available/layte-panel.conf /etc/nginx/conf.d/layte-panel.conf
sudo nginx -t && sudo systemctl reload nginx
# Panel data and the system user (optional):
sudo rm -rf /etc/layte /var/lib/layte && sudo userdel layte
```

Sites created by Layte Panel keep working after an uninstall. Their configs are normal files:
- `/etc/nginx/sites-available/layte-*.conf` (or `/etc/nginx/conf.d/layte-*.conf`)
- `/etc/php/*/fpm/pool.d/layte-*.conf`
- `/etc/cron.d/layte-*`

They still carry the "Managed by Layte Panel" comment. If you reinstall later, the panel only knows about sites that are in its database, so restore your database backup to get them back as managed sites.
