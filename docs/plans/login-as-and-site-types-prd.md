# PRD: Login as a user, and new site types

Status: approved 2026-12-26, not started. Tasks: [login-as-and-site-types-tasks.md](login-as-and-site-types-tasks.md)

## Problem
1. An admin can't see what a [site login](../site-accounts.md) sees. To help a client, or to check what a login is allowed to do, they have to guess or ask for screenshots.
2. **New site** only creates PHP and WordPress sites. Laravel projects, built React/Vue/Angular sites and apps that run on Node.js have to be set up by hand.

## Goals
- An admin opens a site login's panel in one click, uses everything that login can, and switches back in one click.
- **New site** creates WordPress, PHP, Laravel, static and Node.js sites, and explains what each type needs.
- Code reaches the server by upload or by Git deploy.
- It all still runs on a 1 vCPU / 1 GB server, and never touches sites or software Layte didn't set up.

## Who uses it
| Person | Needs |
|---|---|
| Admin | Check and fix a client's site from the client's own view; host any of the site types |
| Site login (client, developer) | Add the new types as subdomains, inside their own CPU, RAM and disk limits |

## Features

### 1. Login as
The admin's own session is marked "viewing as". The user's password and 2FA are never involved, and no second session is created.

**Requirements**
- **Login as** on the Users page and on a site's Panel login card. Site logins only, never another admin.
- While viewing, the admin has exactly the user's rights: the same pages, sites and limits. The server enforces it.
- A bar on every page says who is being viewed and has a **Switch back** button.
- The user's own profile, password, 2FA and sessions can't be changed while viewing.
- The audit log names both people for everything done this way, including starting and switching back.

**Accepted when**
- Every address that is refused to the user is refused to the admin viewing as them.
- An admin who loses the admin role, or a user who is deleted, ends the view at once.
- A browser tab left open from before the switch can't change anything under the wrong identity.

### 2. Site types on New site
**Requirements**
- The page starts with a choice: WordPress, PHP, Laravel, Static, Node.js, Shopify. A type is shown only once it works.
- Each type has a details panel: what Layte creates, what you need first, what to do afterwards.
- Only the fields that type needs are shown.
- Site logins get the same choice when they add a subdomain.

**Accepted when**
- Creating WordPress and PHP sites works as before, in the panel and through existing API calls.

### 3. Laravel
**Requirements**
- Installs the newest Laravel that the chosen PHP version supports, with a MySQL database, a production `.env`, the first migrations and the scheduler as a cron job.
- PHP 8.3 or newer. A version or extension problem is reported before anything is created.
- `APP_URL` follows when SSL is turned on or off.
- An existing project: create a PHP site and upload it.

**Accepted when**
- The new site shows Laravel's welcome page, and `.env` can't be opened from the web.
- If any step fails, nothing is left behind.

### 4. Static sites (React, Vue, Angular)
**Requirements**
- Serves already built files. No PHP and no running process, so it uses no extra RAM.
- "Single-page app" option, on by default: unknown addresses load `index.html`.
- Upload the build as a `.zip` and unpack it in Files, or use SFTP.

**Accepted when**
- Opening or reloading a deep link such as `/products/12` works, and SSL renews.

### 5. Node.js apps
**Requirements**
- Node 22, 24 or 26 per site, installed by Layte. **The server's own Node is never changed.**
- The app runs as the site's Linux user, starts at boot and restarts after a crash.
- Start with an npm script or a `.js` file.
- **App** tab: status, RAM, start, stop, restart, Node version, start command, environment variables, install packages.
- RAM limit per app, 512 MB by default. A site login's apps also count towards its own limits.
- The app's output is in the site's Logs tab.

**Accepted when**
- The app comes back after a reboot and after a crash.
- An app can't read another site's files.
- Saved variable values never appear again in the panel, API, logs or audit log.

### 6. Git deploy
For static and Node.js sites.

**Requirements**
- Repository, branch and optional subfolder. Private repositories use a deploy key per site.
- **Deploy** installs packages, builds and goes live. Works with npm, pnpm and yarn.
- **Roll back** returns to the previous version.
- One build at a time on the server, with a RAM limit and a warning when memory is short.

**Accepted when**
- A build that fails, or an app that doesn't start, leaves the old version running.
- A build that runs out of memory says so and suggests building on your own computer and uploading.

### 7. Shopify
A Shopify *store* runs only on Shopify's servers, so Layte can't host one. It can host code that works with a store.

**Requirements**
- Two presets on the Node.js type, each with a short guide and the variable names filled in: **Shopify app** and **Hydrogen storefront**.
- The Hydrogen guide says that projects made for Shopify's Oxygen hosting need changing to run on plain Node.

**Accepted when**
- Someone can follow the guide from an empty form to a running app over HTTPS.

## Security rules
These add to the rules in [security.md](../security.md).
- No free-text commands. Script names, file paths, versions and repository addresses are checked strictly in the agent, and nothing is passed through a shell.
- Installing packages, building, unpacking and running all happen as the site's user, never as root.
- Node.js and Composer downloads are checked against hashes built into Layte.
- Repository addresses: `https://` and `git@` only.
- Unpacking refuses `..`, links that leave the folder, and archives over the size or file limit.
- App logs are opened as the site's user, so a link can't make root write somewhere else.
- Apps are told to listen on `127.0.0.1`. Layte warns if one listens on every address.
- Variables and deploy keys are kept out of SQLite, the API and the logs.

## Limits to know about
- **Memory:** each Node app needs its own RAM the whole time, unlike PHP. Large builds, such as Next.js, may not fit on a 1 GB server.
- **Downtime:** a Node deploy restarts the app, so expect a few seconds. Running the old and new version together would need twice the RAM.
- **Node updates:** new Node patch versions arrive with Layte releases.

## Not included
- Hosting a Shopify store
- Deploying automatically on every push
- Git deploy for Laravel, and Laravel queue workers
- Docker
- Taking over Node apps that already run on the server

## Delivery
Four pull requests, each useful alone and released separately:
1. Login as
2. Site types and Laravel
3. Static sites and Node.js apps, by upload
4. Git deploy and Shopify

## To confirm while building
- The exact variable names in Shopify's current docs
- Size and file limits for `.zip` files
- The RAM limit for builds on small servers
