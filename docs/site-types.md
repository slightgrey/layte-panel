# Site types

**New site** starts with the type of site. Each type gets its own Linux user, folder and nginx config, and works with SSL, cron, logs, the file manager, SFTP and redirects. Site logins can choose a type too when they add a subdomain.

| Type | For | You get |
|---|---|---|
| WordPress | a new WordPress site | WordPress installed, a database, PHP |
| PHP | your own PHP code, or a project you already have | an empty site, PHP, a database if you want one |
| Laravel | a new Laravel project | Laravel installed with Composer, a database, PHP, the scheduler |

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

**The file limits of PHP** (upload size, memory, time) are under PHP settings on the Overview tab, as for every PHP site.

### A Laravel project you already have
1. Create a site of type **PHP**, with a database.
2. Upload the project to the site's folder over SFTP, so that its `public/` replaces the site's `public/`. Include `vendor/`, or run Composer on your computer first.
3. Put the site's database name, user and password in `.env`, and set `APP_URL`.
4. Import your database on the Database tab.
5. Add a cron job, every minute, if the project uses the scheduler: `/usr/bin/php8.3 artisan schedule:run --quiet`

## Composer
Layte downloads one fixed version of Composer from getcomposer.org the first time it's needed, checks its SHA-256, and keeps it in `/usr/local/lib/layte/`. It doesn't replace a Composer you installed yourself.
