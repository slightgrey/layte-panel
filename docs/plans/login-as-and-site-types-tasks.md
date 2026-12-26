# Tasks: Login as a user, and new site types

Requirements: [login-as-and-site-types-prd.md](login-as-and-site-types-prd.md)

Work from top to bottom. Tick a task only when its "done when" is true and `go test ./...` and `npm test` pass. Every new route also goes into `TestRouteAccessTable`.

## PR 1: Login as
- [x] **1.1 Database.** Migration `0022`: `sessions.view_as_user_id` and `audit_log.admin`.
  - Files: `internal/store/migrations`, `sessions.go`, `audit.go`
  - Done when: an existing database upgrades and the store tests pass.
- [x] **1.2 Session.** `loadSession` uses the viewed user's rights and remembers the real admin.
  - Files: `internal/api/session.go`
  - Done when: a demoted admin or a deleted user ends the view.
- [x] **1.3 Endpoints.** `POST /users/{id}/login-as`, `POST /auth/switch-back`, and `acting_admin` in `GET /auth/me`. A new CSRF token each way.
  - Files: `internal/api/server.go`, `handlers_auth.go`, `handlers_users.go`
  - Done when: viewing as another admin is refused, and an old tab's request fails.
- [x] **1.4 Protected account.** Wrapper `ownAccount` on profile, password, 2FA and session changes.
  - Files: `internal/api/access.go`, `server.go`, `access_test.go`
  - Done when: all of them answer 403 `viewing_as` while viewing.
- [x] **1.5 Audit.** Rows name the user and the admin.
  - Files: `internal/agent/protocol.go`, `cmd/layte/audit.go`, `actorOf`, `auditPanel`, `handlers_dashboard.go`
  - Done when: agent actions and panel actions both record it, as do start and switch back.
- [x] **1.6 Panel.** "Login as" buttons and the bar with "Switch back".
  - Files: `web/src/components/PanelLoginCard.tsx`, `Layout.tsx`, `web/src/pages/Users.tsx`, `web/src/api`
  - Done when: web tests pass, and it's checked in light, dark and phone width.
- [ ] **1.7 Ship.** Update `site-accounts.md` and `security.md` (`openapi.json` only covers API key routes, so it stays); then PR, release, live.

## PR 2: Site types and Laravel
- [x] **2.1 Database.** Migration `0023`: `sites.kind` (`app_json` moved to PR 3, where it is first used).
  - Done when: every existing site reads as `php`.
- [x] **2.2 Create request.** `kind`, with validation per type.
  - Files: `internal/sites/sites.go`
  - Done when: API calls without `kind` work as before.
- [x] **2.3 New site page.** Type picker and details panel.
  - Files: `web/src/pages/NewSite.tsx`
  - Done when: creating WordPress and PHP sites is unchanged, and the subdomain form has the picker too.
- [x] **2.4 Composer.** Download pinned by version and hash, like WP-CLI.
  - Files: `internal/actions/laravel.go`
  - Done when: a file with the wrong hash is refused.
- [x] **2.5 Install action.** `laravel.install`: create the project, move it into place, write `.env`, run migrations.
  - Done when: no password shows in the process list, logs or audit log.
- [x] **2.6 Create flow.** PHP checks first, then install, then the scheduler cron job, with rollback.
  - Files: `internal/sites/sites.go`, `laravel.go`
  - Done when: a failure at any step leaves nothing behind.
- [x] **2.7 HTTPS.** `APP_URL` changes when SSL is turned on or off.
  - Files: `internal/sites/ssl.go`
  - Done when: links on the site use the right scheme both ways.
- [ ] **2.8 Ship.** VM test, new `docs/site-types.md`; then PR, release, live.

## PR 3: Static sites and Node.js apps (upload)
- [ ] **3.1 nginx templates.** `nginx-static` and `nginx-node`, sharing the top part with the PHP one.
  - Files: `internal/templates`
  - Done when: the existing PHP golden files are unchanged.
- [ ] **3.2 PHP-only features.** Refused by the server and hidden in the panel for these types.
  - Files: every use of `LayteConfigs()` and `PHPVersion`; `SiteDetail.tsx`, `SiteShell.tsx`
  - Done when: each of those endpoints has a test.
- [ ] **3.3 Static sites.** With the single-page app option.
  - Done when: a deep link loads and SSL renews.
- [ ] **3.4 Unpack .zip.** In Files, as the site's user.
  - Files: `internal/fileops`, `web/src/pages/SiteFiles.tsx`
  - Done when: `..`, links and oversized archives are refused.
- [ ] **3.5 Node runtime.** Install 22, 24 and 26 with pinned hashes, amd64 and arm64.
  - Files: `internal/actions/noderuntime.go`
  - Done when: a wrong hash is refused and the server's own Node is untouched.
- [ ] **3.6 App service.** Unit file, `layte app-run`, port assignment, logrotate.
  - Files: `internal/actions/app.go`, `cmd/layte`
  - Done when: the app survives a reboot and a crash, and can't read other sites.
- [ ] **3.7 Environment variables.** Root-only file; names shown, values never.
  - Done when: a test searches the API, logs and audit log for a saved value and finds nothing.
- [ ] **3.8 App tab.** Status, start/stop/restart, Node version, start command, variables, install and restart.
  - Files: `web/src/pages/SiteApp.tsx`, `internal/api/handlers_app.go`
  - Done when: every action works for an admin and for a site login.
- [ ] **3.9 Limits.** Apps move in and out of the login's limits.
  - Files: `internal/sites/account.go`
  - Done when: adding and deleting a login both work while the app runs.
- [ ] **3.10 Clean-up.** Deleting a site or a failed create removes the service, port, variables and logrotate file.
  - Done when: a test finds nothing left.
- [ ] **3.11 Ship.** VM test with Express, Next.js and a React build; docs; then PR, release, live.

## PR 4: Git deploy and Shopify
- [ ] **4.1 Repository settings.** Address, branch, subfolder. Git is installed if missing.
  - Files: `internal/actions/deploy.go`
  - Done when: `ext::`, `file://` and addresses starting with `-` are refused.
- [ ] **4.2 Deploy keys.** One per site; only the public key is shown.
  - Done when: a private GitHub repository clones.
- [ ] **4.3 Builds.** RAM-limited, one at a time, output in `logs/deploy.log`.
  - Done when: a build that runs out of memory fails cleanly and gives advice.
- [ ] **4.4 Static deploy.** The build output replaces `public/`; the previous one is kept.
  - Done when: a failed build leaves the site as it was.
- [ ] **4.5 Node deploy.** Into `releases/<id>/`, with automatic fallback.
  - Done when: a broken deploy leaves the old version running.
- [ ] **4.6 Roll back.** Button for the previous version, static and Node.
  - Done when: it works after a good deploy and after a failed one.
- [ ] **4.7 Shopify.** Two presets and their guides.
  - Done when: the variable names match Shopify's current docs.
- [ ] **4.8 Ship.** VM test, docs; then PR, release, live.
