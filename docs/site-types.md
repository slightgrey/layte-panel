# Site types

**New site** starts with the type of site. Each type gets its own Linux user, folder and nginx config, and works with SSL, cron, logs, the file manager, SFTP and redirects. Site logins can choose a type too when they add a subdomain.

| Type | For | You get |
|---|---|---|
| WordPress | a new WordPress site | WordPress installed, a database, PHP |
| PHP | your own PHP code, or a project you already have | an empty site, PHP, a database if you want one |
| Laravel | a new Laravel project, or yours from Git | Laravel installed with Composer, a database, PHP, the scheduler |
| Static | a built React, Vue or Angular app, or plain HTML | a site that serves your files; nothing runs on the server |
| Shopify | a custom Shopify app or a Hydrogen storefront | a Node.js site with a guide for the variables it needs |
| Node.js | Express, Next.js, Nuxt, NestJS and other apps that run on Node | its own Node.js, a service that keeps the app running, a small example app |

## Laravel
Layte creates a new project with Composer, as the site's own user:

- The project is in `/home/<user>/<domain>/`. Laravel's `public/` is the folder nginx serves, so `.env`, the code and `storage/` can't be reached from the web.
- `.env` is set to production with debug off, the site's address, a new `APP_KEY` and the site's MySQL database. Only the site's user can read it. The database password is shown once after creation too.
- The first migrations have run. Sessions and the cache are kept in the database, which is Laravel's default.
- `artisan schedule:run` runs every minute. You can pause or delete it on the Cron tab.
- Development packages (PHPUnit, Pint and so on) aren't installed. To work on the project, copy it to your computer and run `composer install` there.

**What it needs:** PHP 8.3 or newer with the extensions Laravel uses. Layte checks this first. If an extension is missing, the message says which package to install.

**HTTPS:** turning SSL on or off changes `APP_URL` in `.env` as well.

**PHP version:** switching PHP moves the scheduler to the new version. Versions Laravel can't run on are refused.

**Logs:** `storage/logs/laravel.log` is on the Logs tab, next to the site's nginx and PHP logs.

**Queues:** Layte doesn't run a queue worker, so `QUEUE_CONNECTION` is `sync`: queued jobs run right away, in the same request. If you use the `database` queue, add a cron job that works it off, for example every minute:
```
/usr/bin/php8.3 artisan queue:work --stop-when-empty --max-time=55
```

**Admin page:** Laravel has none, and no login either. [Filament](https://filamentphp.com/docs) is a free one:

1. Add it to the project on your computer, and create its panel: `composer require filament/filament`, then `php artisan filament:install --panels`.
2. Say in `app/Models/User.php` who may sign in: `canAccessPanel()`, from Filament's `FilamentUser` interface. On a live site nobody gets in without it.
3. [Deploy the project from Git](#laravel-from-git). Filament needs PHP's `intl` extension (`sudo apt install php8.3-intl`, for your PHP version).
4. On the site's **Overview** tab, under **Admin panel**, enter a name and an email address. Layte creates the user and shows the password once, with the address to sign in at. It also marks the email address as verified, and tells you if `canAccessPanel()` doesn't let that user in.

If the project has several Filament panels, the user is made for the default one.

**The file limits of PHP** (upload size, memory, time) are under PHP settings on the Overview tab, as for every PHP site.

### A Laravel project you already have
If it is in a Git repository, create a **Laravel** site and [deploy it from Git](#laravel-from-git). If it has data you need, import your database first (Database tab), and copy `APP_KEY` from your old `.env`: Laravel can't read encrypted data without it.

To upload it instead:

1. Create a site of type **PHP**, with a database.
2. Upload the project to the site's folder over SFTP, so that its `public/` replaces the site's `public/`. Include `vendor/`, or run Composer on your computer first.
3. Put the site's database name, user and password in `.env`, and set `APP_URL`.
4. Import your database on the Database tab.
5. Add a cron job, every minute, if the project uses the scheduler: `/usr/bin/php8.3 artisan schedule:run --quiet`

## Static
nginx serves the files in `public/`. There is no PHP and no running program, so the site needs almost no RAM.

[Deploy it from Git](#deploy-from-git), or upload it:

1. Build the app on your computer (`npm run build`).
2. Upload what is **inside** the build folder (`dist`, `build` or `out`) to `public/` on the Files & SFTP tab. A `.zip` is quickest: upload it and press **Unpack**.

**Single-page app** (App tab, on by default): an address that isn't a file opens `index.html`, so your app's own pages work when someone opens or reloads them. Missing scripts, styles and images still answer 404. Turn it off for a plain HTML site: unknown addresses then answer 404, with your `404.html` if there is one, and `/about` opens `about.html`.

Browsers check `index.html` for changes on every visit, and keep scripts, styles and images for 30 days. Build tools put a hash in those file names, so a new build shows at once.

## Node.js
Your app is in `/home/<user>/<domain>/app/`, outside the web root. It listens on a port on 127.0.0.1, and nginx passes visitors on to it (WebSockets too).

**The app must listen on the port in the `PORT` variable**, for example `app.listen(process.env.PORT, process.env.HOST)`. Layte picks the port. `HOST` is `127.0.0.1`; if your app listens on every address instead, the App tab warns you. Next.js and Nuxt read `PORT` by themselves.

### Put your app there
[Deploy it from Git](#deploy-from-git), or upload it:

1. Upload the project to `app/` without `node_modules` (a `.zip` can be unpacked there). `package.json` must be right inside `app/`. Delete the example's `server.js` if your project doesn't have one.
2. On the **App** tab, add the variables your app needs. You can paste a whole `.env` file.
3. Press **Install packages and restart**. Layte installs exactly what `package-lock.json` says, if there is one. Tick **Also run the build script** for projects that need `npm run build`.
4. If your project doesn't start with the `start` script of `package.json`, change the start command: another script's name, or a file such as `dist/main.js`.

**Building needs RAM**, far more than the running app: see [RAM for a build](#ram-for-a-build).

### How it runs
- A service of its own (`layte-app-<domain>.service`) runs the app as the site's Linux user. It starts with the server and restarts after a crash. After 5 crashes in 2 minutes it stays stopped; the App tab shows why.
- It sees only its own site's folder; the rest of the system is read-only or hidden.
- RAM limit: 512 MB unless you change it. Above it, the app is stopped and started again. Apps of a site login count towards the login's limits too.
- When you change the settings and the app doesn't start with them, the previous settings come back.
- What the app prints is in `logs/app.log`, and what installing and building print in `logs/deploy.log`. Both are on the Logs tab.

### Node.js versions
You choose 22, 24 or 26 per site. Layte downloads it from nodejs.org the first time it's needed, checks its SHA-256, and keeps it in `/usr/local/lib/layte/node/`. It never uses or changes a Node.js you installed yourself. New versions of Layte Panel bring new Node.js releases; the App tab then offers **Update**.

A cron job that runs a script of the app needs the full path to Node, which you find with the version shown on the App tab: `/usr/local/lib/layte/node/<version>/bin/node app/job.js`. After an update of Node.js, change it to the new version. Cron jobs don't get the app's variables.

### Variables
Variables are kept in a file only root can read. The panel shows their names, never their values, and the audit log doesn't contain the values either. The app and its build get them.

## Deploy from Git
For static, Node.js and Laravel sites, on the **App** tab:

1. Enter the repository's address and press **Save repository**. Branch and subfolder are optional.
2. For a private repository, use its `git@…` address, press **Create the key**, and add the key to the repository (on GitHub: Settings → Deploy keys, without write access). Each site has its own key.
3. Press **Deploy**. Layte fetches the newest commit, installs the packages, runs the `build` script if there is one, and puts the result live. (Laravel has a few more steps, [see below](#laravel-from-git).)

You start each deploy yourself; pushing to the repository doesn't. Addresses with a password or token in them are refused.

| | Static | Node.js |
|---|---|---|
| Goes live | the build's folder replaces `public/`. Layte finds `dist`, `build`, `out` and Angular's `dist/<name>/browser`; set **Build folder** for another one. A repository without a build script is served as it is | the app runs from its own folder, `releases/<time>/` |
| If it fails | the site isn't touched | the previous version runs again |
| Interruption | none you would notice | a few seconds, while the app restarts |
| Kept | the previous `public/` | the previous version |

**Roll back** puts the previous version live again. Pressing it once more returns to the newer one. It doesn't undo changes to your database.

- **Package manager:** npm, pnpm or Yarn, by the `packageManager` field in `package.json` or the lockfile. With a lockfile, exactly its versions are installed.
- **Setup script** (Node.js): a script from `package.json` that runs after the build and before the new version starts, like database migrations.
- **Variables:** the build can read the site's variables. In a static site, whatever the build puts into the files can be read by every visitor.
- **Files your app writes** (uploads, an SQLite database) don't belong in the project's folder: every deploy starts with a fresh one. Keep them in a folder like `/home/<user>/<domain>/data`.

### Laravel from Git
A deploy gets the new version ready in a folder of its own, while the site runs on:

1. It fetches the repository and runs `composer install --no-dev`, with the site's PHP version. `composer.lock` decides the versions, so commit it.
2. If `package.json` has a `build` script, it installs the packages and builds the assets. A repository that already has `public/build/manifest.json` skips this.
3. The site shows Laravel's maintenance page for a few seconds. The new version takes the place of the old one in `/home/<user>/<domain>/`, and `storage:link` and `migrate --force` run.
4. Layte opens the home page. If a migration failed, or the page worked before and now answers with an error, the old version comes back.

| | |
|---|---|
| **Stays** | `.env`, `storage/`, SQLite files in `database/`, the data in the database, and files at the top of the site's folder that the repository doesn't have |
| **Is replaced** | everything else that is in the repository, whole folders at a time. The replaced version is kept for **Roll back** |

- **Settings** belong in the site's `.env` (Files & SFTP tab). A `.env` in the repository is ignored. After a change of `.env`, no deploy is needed, unless you cache the settings (see below).
- **Uploads** belong in `storage/app/public`. Files your app saves straight into `public/` are gone after a deploy.
- **The first deploy** replaces the project Layte created. Its tables are dropped if they are exactly those of a new Laravel project and hold no users or jobs, so your own first migrations can run. In every other case the database is left alone.
- **Migrations aren't undone**, by a failed deploy or by **Roll back**. Write them so that the previous version still works.
- **Cached settings:** if you ran `php artisan optimize`, each deploy runs it again. If you didn't, Layte doesn't either, so changes to `.env` count at once.
- **Paid packages** (Nova, Flux Pro and others): put Composer's `auth.json` in the site's folder. Only deploys use it, and it's never in the web root.
- **PHP's opcache** notices changed files within 2 seconds, and a deploy waits for that. If you turned `opcache.validate_timestamps` off on the server, restart PHP-FPM after each deploy.
- **Maintenance mode** you turned on yourself stays on.
- A queue worker you run through cron picks up the new code when it starts next.

## RAM for a build
Installing packages and building takes much more RAM than running the site. **New site** and the **App** tab show how much is free now, how much of it a build can use (128 MB stay for the server and its sites), and what builds usually take:

| Project | RAM for a build |
|---|---|
| Small React or Vue app (Vite) | about 400 MB |
| Small Next.js or Nuxt app | about 500 MB |
| Small Angular app | about 600 MB |
| Bigger projects | 1 GB or more |

| Laravel: PHP packages only | about 150 MB |
| Laravel with the assets of a small project (Vite) | about 350 MB |

They are measured with the tools' starter projects, plus some margin, except for "bigger projects", which is an estimate: a project with many packages or pages can need several GB.

- With too little RAM for even a small build, Layte asks before it starts one.
- One build runs at a time. If it runs out of RAM, it is stopped, the message says so, and the site stays as it is.
- The builds of a site login also stay inside the login's RAM limit.
- **On a small server, build on your computer and upload the result.** A static site then needs almost no RAM on the server, and a Node.js app only what it takes to run. For Laravel, take `/public/build` out of `.gitignore` and commit the built assets.

## Shopify
A Shopify store always runs at Shopify; it can't be hosted here. What can run here is code that works with a store. The **Shopify** type creates a Node.js site with HTTPS ticked, and a guide on its App tab:

- **A Shopify app**, made with Shopify's app template. It needs `SHOPIFY_API_KEY`, `SHOPIFY_API_SECRET` and `SHOPIFY_APP_URL` (`https://` and your domain), and `SCOPES` unless Shopify manages the installation. `shopify app env show` prints the values. The template's `setup` script is set as the setup script. The template keeps its sessions in an SQLite file inside the project: point Prisma to a MySQL database or to a file outside `releases/`, or every deploy signs your merchants out.
- **A Hydrogen storefront.** It needs `PUBLIC_STORE_DOMAIN`, `PUBLIC_STOREFRONT_API_TOKEN`, `PRIVATE_STOREFRONT_API_TOKEN` and `SESSION_SECRET`; some frameworks want a prefix, such as `NEXT_PUBLIC_`. A project made for Shopify's Oxygen hosting needs a Node.js server entry before it runs here.

## Download many files at once
On the **Files & SFTP** tab, tick files and folders (or the box at the top for all of them) and press **Download .zip**. The archive is made while it downloads, so it takes no space on the server. Links are left out; if anything else couldn't be read either, `NOT-INCLUDED.txt` in the archive lists it. **Delete** works on everything ticked, too.

A folder like `node_modules` or `vendor` has thousands of small files and takes the longest. You can usually leave it out and install it again from the lockfile.

## Unpack a .zip
Files & SFTP → **Unpack**, next to a `.zip`, puts its content in the folder you're in and replaces files with the same name. It works as the site's user. Archives with links or with paths that lead outside the folder are refused, and so are archives of more than 100,000 files or 2 GB unpacked.

## Composer
Layte downloads one fixed version of Composer from getcomposer.org the first time it's needed, checks its SHA-256, and keeps it in `/usr/local/lib/layte/`. It doesn't replace a Composer you installed yourself.
