// Mirrors the Go JSON types in internal/api and internal/actions.

export type Role = "admin" | "site";

export interface User {
  id: number;
  username: string;
  role: Role;
  /** Shown instead of the username when set (Account page). */
  display_name?: string;
  /** Site accounts: their main site and how many subdomains they may add. */
  site_id?: number;
  max_subdomains?: number;
}

export interface MeResponse {
  user: User;
  csrf_token: string;
  /** Set while this admin views the panel as `user` ("Login as"). */
  acting_admin?: string;
}

export interface LoginResponse {
  totp_required: boolean;
  /** No 2FA yet (site accounts): set it up in the browser. */
  totp_setup?: boolean;
  csrf_token: string;
}

export interface AccountSession {
  id: string;
  current: boolean;
  ip: string;
  user_agent: string;
  remember: boolean;
  created_at: string;
  last_seen_at: string;
}

/** GET /account: the logged-in user's own settings. */
export interface AccountResponse {
  username: string;
  role: Role;
  display_name: string;
  email: string;
  totp_set_up: boolean;
  created_at: string;
  sessions: AccountSession[];
}

export interface TOTPSetupResponse {
  secret: string;
  uri: string;
}

/** A panel login, as the admin's Users page shows it. */
export interface Account {
  id: number;
  username: string;
  role: Role;
  site_id?: number;
  site_domain?: string;
  max_subdomains: number;
  subdomains: number;
  totp_set_up: boolean;
  locked: boolean;
  /** A setup link is pending until then. */
  setup_expires?: string;
  /** Resource limits of a site login (0 = none). */
  limits?: { cpu_percent: number; memory_mb: number; disk_mb: number };
  created_at: string;
}

/** A one-time setup link for a login, shown once to the admin. */
export interface SetupLink {
  username: string;
  setup_url: string;
  expires_at: string;
}

export interface UsersResponse {
  users: Account[];
}

export interface SectionError {
  code: string;
  message: string;
}

/** Each dashboard section has either data or an error. */
export interface Section<T> {
  data?: T;
  error?: SectionError;
}

export interface Disk {
  path: string;
  total: number;
  free: number;
  used: number;
}

export interface SystemInfo {
  hostname: string;
  os: string;
  os_version_id: string;
  kernel: string;
  uptime_seconds: number;
  cpus: number;
  load: [number, number, number];
  memory: { total: number; available: number; used: number; swap_total: number; swap_used: number };
  disks: Disk[];
  /** Public IPs (IPv4 first), or private IPv4s when the server has no public one. */
  ips: string[];
}

export interface Service {
  name: string;
  description: string;
  installed: boolean;
  active: string;
  sub: string;
  enabled: string;
}

export interface Version {
  name: string;
  installed: boolean;
  version?: string;
  error?: string;
  /** Who ships its security updates, and until when ("2029-05-31"). Only MySQL from Ubuntu for now. */
  support?: { by: string; until: string };
}

export interface Package {
  name: string;
  version: string;
  from: string;
  security: boolean;
  /** Ubuntu's phased rollout hasn't reached this server yet. */
  phased?: boolean;
}

export interface Updates {
  /** Ready to install (phased ones not counted). */
  total: number;
  security: number;
  /** Deferred by Ubuntu's phased rollout. */
  phased: number;
  packages: Package[];
  checked_at: string;
}

export type SiteKind = "php" | "laravel" | "static" | "node";

/** How a static or Node.js site runs (empty for PHP sites). */
export interface AppSettings {
  /** Static: unknown addresses open index.html. */
  spa?: boolean;
  /** Node.js line, like "24". */
  node?: string;
  /** A package.json script ("start") or a file ("server.js"). */
  start?: string;
  memory_mb?: number;
  /** Where the app listens on 127.0.0.1 (set by the server). */
  port?: number;
  /** What a Node.js site was made for; only its guide depends on it. */
  preset?: "shopify-app" | "hydrogen";
}

/** One version of a static or Node.js site; no dir and commit = uploaded files. */
export interface Deployed {
  dir?: string;
  commit?: string;
  /** Unix seconds. */
  at?: number;
}

/** Where Deploy takes a site from. */
export interface AppSource {
  repo?: string;
  branch?: string;
  subdir?: string;
  /** Static: the build's folder. */
  output?: string;
  /** Node.js: a package.json script run before a new version starts. */
  setup?: string;
}

/** A site's app as the server returns it. */
export interface SiteApp extends AppSettings, AppSource {
  current: Deployed;
  previous: Deployed;
  can_roll_back?: boolean;
}

/** GET /sites/{id}/app */
export interface AppStatus {
  /** systemd's: active, activating, failed, inactive. */
  state: string;
  enabled: boolean;
  result?: string;
  exit_status?: number;
  restarts: number;
  since?: string;
  memory_bytes: number;
  node_version: string;
  /** What Layte Panel offers for the same line now. */
  node_latest: string;
  /** Its answer to GET / (0 = none). */
  http_status: number;
  /** It listens on every address, not just 127.0.0.1. */
  exposed: boolean;
  /** Names only; values are never sent back. */
  variables: string[];
  /** The site's public deploy key, once it's made. */
  deploy_key?: string;
  /** RAM a build could use now. */
  build_memory_mb: number;
  /** The server's RAM; 0 for site logins. */
  total_memory_mb: number;
  free_memory_mb: number;
  /** The RAM limit of the site's login, if it has one. */
  plan_memory_mb?: number;
}

export interface NodeVersion {
  major: string;
  version: string;
  eol: string;
}

export interface Site {
  id: number;
  domain: string;
  aliases: string[];
  system_user: string;
  root_path: string;
  php_version: string;
  managed: boolean;
  source: "created" | "imported";
  adopted: boolean; // imported, then adopted: runs as system_user with a Layte pool
  /** Adopted, and Layte manages its nginx config and pool (files stay in root_path). */
  nginx_managed: boolean;
  wordpress: boolean;
  /** What runs the site (WordPress sites are php). */
  kind: SiteKind;
  app: SiteApp;
  ssl: boolean;
  db_name: string;
  db_user: string;
  status: "creating" | "active" | "failed" | "deleting";
  nginx_conf: string;
  fpm_pool: string;
  cert_path: string;
  /** PHP settings (sites Layte created); empty fields mean the defaults. */
  php_settings: PHPSettings;
  /** Page cache (nginx FastCGI cache; WordPress sites Layte created). */
  page_cache: PageCache;
  /** Redirects in the site's nginx config (sites whose config Layte manages). */
  redirects: Redirect[];
  /** PHP's shell functions (exec, system, …) are disabled in the site's pool. */
  block_php_shell: boolean;
  /** Set on a subdomain site: its main site (they share the Linux user and the site account). */
  parent_site_id?: number;
  created_at: string;
  updated_at: string;
}

/** PUT /sites/{id}/php-settings. Sizes like "256M" or "1G". */
export interface PHPSettings {
  memory_limit?: string;
  /** upload_max_filesize and post_max_size (and nginx's client_max_body_size). */
  upload_max?: string;
  max_execution_time?: number;
  max_input_vars?: number;
}

/** One redirect: an exact path (with or without trailing slash) to a path or http(s) URL. */
export interface Redirect {
  from: string;
  to: string;
  code: 301 | 302;
}

/** PUT /sites/{id}/page-cache */
export interface PageCache {
  enabled?: boolean;
  /** Minutes a cached page stays fresh (0/absent = 60). */
  ttl_minutes?: number;
}

export interface SitesResponse {
  sites: Site[];
}

export interface ScanResponse extends SitesResponse {
  found: number;
  added: number;
  removed: number;
}

export interface AdoptPreview {
  domain: string;
  web_root: string;
  php_version: string;
  pool_file: string;
  pool_name: string;
  old_user: string;
  old_group: string;
  unsafe?: string[];
  blockers?: string[];
  pool_diff: string[]; // "+ line" / "- line" / "  line"
  pool_hash: string;
  log_files?: string[];
  username: string; // suggested new user
}

/** GET /sites/{id}/takeover: what letting Layte manage an adopted site's nginx config changes. */
export interface TakeoverPreview {
  domain: string;
  web_root: string;
  php_version: string;
  ssl: boolean;
  own_cert: string; // certbot live folder of the certificate kept at first ("" = none usable)
  vhost_file: string; // the admin's file, as nginx loads it
  kept_as: string; // where it goes ("" = only the sites-enabled link is removed)
  new_vhost_file: string;
  pool_file: string;
  new_pool_file: string;
  vhost_diff: string[]; // "+ line" / "- line" / "  line"
  pool_diff: string[];
  vhost_hash: string;
  blockers?: string[];
  warnings?: string[]; // custom nginx rules that won't be kept
  email: string; // Let's Encrypt email on file
}

export interface DiskUsage {
  path: string;
  total: number; // bytes
  parts?: { name: string; bytes: number }[];
}

export interface Vhost {
  path: string;
  content: string;
  managed: boolean;
}

export interface Certificate {
  name: string;
  domains: string[];
  issuer: string;
  not_before: string;
  not_after: string;
  managed: boolean;
  path: string;
  serial: string;
  fingerprint: string; // SHA-256
  key_type: string;
  signature: string;
  auto_renew: boolean;
  days_left: number;
  state: "ok" | "expiring" | "expired";
  site_id?: number;
  site_domain?: string;
}

export interface CertificatesResponse {
  certificates: Certificate[];
  email: string;
}

export interface DatabaseRow {
  name: string;
  size: number;
  system: boolean;
  managed: boolean;
  user?: string;
  site_id?: number;
  site_domain?: string;
  wordpress?: boolean;
  linked?: boolean; // existing database linked to an adopted site: never dropped or reset
}

/** A row on a site's Database tab. */
export interface SiteDatabaseRow extends DatabaseRow {
  /** The site's own config (wp-config.php, Laravel's .env) names it. */
  in_use: boolean;
  /** Made with the site, and Layte can't tell which one the site uses. */
  main: boolean;
  can_drop: boolean;
}

export interface SiteDatabasesResponse {
  engine: string;
  databases: SiteDatabaseRow[];
  /** Site logins: databases of all their sites, and how many they may have (0 = no limit). */
  used: number;
  limit: number;
  /** What a site login's database names start with ("" = anything). */
  name_prefix: string;
}

export interface DatabasesResponse {
  engine: string;
  databases: DatabaseRow[];
}

export interface SecretsResponse {
  secrets: Record<string, string>;
}

export interface CronJob {
  id: number;
  site_id: number;
  site_domain: string;
  schedule: string;
  command: string;
  enabled: boolean;
  created_at: string;
}

export interface CronResponse {
  jobs: CronJob[];
  wp_cron: Record<string, string>; // site id → suggested WP-Cron command
}

export interface LogSource {
  path: string;
  label: string;
  domain?: string;
  site_id?: number;
}

/** GET/PUT /sites/{id}/wp-debug */
export interface WPDebugState {
  enabled: boolean;
  /** Where WordPress debug messages go ("" if unknown). */
  log_path: string;
}

export interface LogSourcesResponse {
  sources: LogSource[];
}

export interface FileEntry {
  name: string;
  type: "dir" | "file" | "symlink" | "other";
  size: number;
  mode: string;
  mtime: string;
}

export interface FileList {
  entries: FileEntry[];
  read_only: boolean;
  root: string;
}

export interface FileContent {
  content: string;
  size: number;
  read_only: boolean;
}

export interface UFWRule {
  num: number;
  to: string;
  action: string;
  from: string;
  v6: boolean;
  text: string;
  locked: boolean;
}

export interface FailedLogin {
  ip: string;
  count: number;
  last: string;
  users: string[];
}

/** "Behind Cloudflare": real visitor IPs for sites using Cloudflare's proxy. */
export interface CloudflareStatus {
  enabled: boolean;
  up_to_date: boolean; // the file matches this version's list of Cloudflare ranges
  ranges: number;
  list_date: string;
  conflicts?: string[]; // other nginx files that already set this up for all sites
  problem?: string; // why it can't be turned on here
}

/** sshguard: blocks IPs after failed SSH logins (installed by the admin). */
export interface SSHGuardStatus {
  installed: boolean;
  running: boolean;
  blocked_now: number;
  permanent: number;
  attacks_24h: number;
  blocks_24h: number;
  recent: { time: string; address: string; for: string }[];
}

export interface SecurityResponse {
  overview: {
    ufw: { installed: boolean; active: boolean; default_incoming: string; rules: UFWRule[] };
    ssh_ports: string[];
    reboot_required: boolean;
    failed_logins: FailedLogin[];
    failed_total: number;
    cloudflare: CloudflareStatus;
    sshguard: SSHGuardStatus;
  };
  updates: Updates;
  updates_error?: SectionError;
}

export interface APIKey {
  id: number;
  name: string;
  prefix: string;
  scopes: string[];
  created_at: string;
  last_used_at?: string;
  expires_at?: string;
  revoked_at?: string;
}

export interface KeysResponse {
  keys: APIKey[];
  scopes: { name: string; description: string }[];
}

export interface JobEvent {
  seq: number;
  time: string;
  type: "step" | "log" | "done";
  step?: string;
  status?: "running" | "done" | "failed" | "succeeded";
  message?: string;
}

export interface JobInfo {
  id: string;
  kind: string;
  site_id?: number;
  status: "running" | "succeeded" | "failed";
  error?: string;
  events: JobEvent[];
  has_secret: boolean;
  created_at: string;
  finished_at?: string;
}

export interface CreateSiteRequest {
  domain: string;
  kind: SiteKind;
  aliases: string[];
  username?: string;
  /** PHP and Laravel sites only. */
  php_version?: string;
  /** Static and Node.js sites only. */
  app?: AppSettings;
  create_db: boolean;
  wordpress?: { title: string; admin_user: string; admin_email: string };
  /** A subdomain site of this main site (shares its Linux user). */
  parent_site_id?: number;
  /** Issue a Let's Encrypt certificate once the site is live (DNS must point here). */
  ssl?: { email: string };
}

export interface DeleteSiteRequest {
  confirm_domain: string;
  remove_files: boolean;
  drop_db: boolean;
}

export interface JobStarted {
  job_id: string;
  site_id: number;
}

export interface Dashboard {
  system: Section<SystemInfo>;
  services: Section<Service[]>;
  versions: Section<Version[]>;
  updates: Section<Updates>;
}

export interface MemDetail {
  total: number;
  available: number;
  free: number;
  buffers: number;
  cached: number;
  shmem: number;
  swap_total: number;
  swap_free: number;
  apps_used: number;
  processes_rss: number;
}

export interface ProcInfo {
  pid: number;
  user: string;
  name: string;
  command: string;
  group: string;
  rss: number;
  cpu: number; // % of the whole machine
}

export interface ProcGroup {
  name: string;
  processes: number;
  rss: number;
  cpu: number;
}

export interface ProcessesResult {
  cpus: number;
  load: [number, number, number];
  uptime_seconds: number;
  memory: MemDetail;
  groups: ProcGroup[];
  processes: ProcInfo[];
  sample_ms: number;
}

export interface DiskBreakdown {
  path: string;
  total: number;
  entries: { path: string; bytes: number }[];
  partial?: boolean;
}

export interface PlannedPkg {
  name: string;
  from?: string; // installed version ("" = new package)
  to: string;
  origin: string;
  security: boolean;
}

export interface UpgradePlan {
  upgrades: PlannedPkg[];
  new_packages: PlannedPkg[];
  removals: string[];
  kept_back: string[];
  /** Ubuntu releases these gradually; this server's turn hasn't come (installing by name still works). */
  phased: string[];
  restarts: string[];
  reboot_likely: boolean;
  hash: string;
}

/** GET/PUT /settings/alerts: email alerts. Secrets are write-only. */
export interface AlertSettings {
  enabled: boolean;
  provider: "smtp" | "resend";
  smtp_host: string;
  smtp_port: number;
  smtp_security: "starttls" | "tls" | "none";
  smtp_username: string;
  from: string;
  to: string[];
  ssl: boolean;
  services: boolean;
  disk: boolean;
  disk_percent: number;
  updates: boolean;
  has_smtp_password: boolean;
  has_resend_api_key: boolean;
}

/** The form sent to PUT /settings/alerts and POST /settings/alerts/test. A blank secret keeps the saved one. */
export type AlertSettingsInput = Omit<AlertSettings, "has_smtp_password" | "has_resend_api_key"> & {
  smtp_password?: string;
  resend_api_key?: string;
};

/** GET /settings/panel-update: updating Layte Panel itself. */
export interface PanelUpdate {
  current: string;
  /** False on a development build. */
  supported: boolean;
  /** What the last check found; null if not checked yet. */
  latest: { version: string; url: string; published_at: string } | null;
  checked_at: string | null;
  available: boolean;
  /** The update that is running, or how the last one ended. */
  last: {
    status: "running" | "succeeded" | "failed";
    from: string;
    to: string;
    step?: string;
    error?: string;
    rolled_back?: boolean;
    started_at: string;
    finished_at?: string;
  } | null;
}
