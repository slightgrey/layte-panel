import { ArrowLeft } from "lucide-react";
import { type FormEvent, useEffect, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { defaultNode, useNodeVersions } from "@/api/app";
import { useMe } from "@/api/auth";
import { useCreateSite, usePHPVersions, useSite } from "@/api/sites";
import { useCertificates } from "@/api/ssl";
import { useSystemInfo } from "@/api/system";
import type { SetupLink } from "@/api/types";
import { useCreateUser } from "@/api/users";
import { BuildRamCheck, serverBuildRam } from "@/components/BuildRamCheck";
import { defaultLimits, LimitsFields, limitsBody } from "@/components/PanelLoginCard";
import type { Preset } from "@/components/ShopifyGuide";
import { type SiteType, SiteTypePicker } from "@/components/SiteTypePicker";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox, Field, Select } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import { FormError } from "./AuthShell";

const domainRe = /^(?=.{1,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*$/i;

/** Mirrors validate.DefaultUsername on the server (just for the placeholder). */
function defaultUsername(domain: string) {
  let u = domain.toLowerCase().replace(/^www\./, "").replace(/[^a-z0-9]/g, "");
  if (!/^[a-z]/.test(u)) u = "site" + u;
  return u.slice(0, 24);
}

/** Laravel 13 needs PHP 8.3 (the server checks this too). */
function runsLaravel(version: string) {
  const [major = 0, minor = 0] = version.split(".").map(Number);
  return major > 8 || (major === 8 && minor >= 3);
}

const labelRe = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/i;

export function NewSitePage() {
  const navigate = useNavigate();
  const php = usePHPVersions();
  const create = useCreateSite();
  const user = useMe().data?.user;
  const isAdmin = user?.role === "admin";
  // A subdomain site of a main site: always for site accounts, ?parent=<id> for admins.
  const [params] = useSearchParams();
  const parentId = isAdmin ? Number(params.get("parent")) || 0 : (user?.site_id ?? 0);
  const parent = useSite(parentId, parentId > 0);
  const sub = parentId > 0;
  const [label, setLabel] = useState("");

  const [domain, setDomain] = useState("");
  const [aliases, setAliases] = useState("");
  const [username, setUsername] = useState("");
  const [phpVersion, setPhpVersion] = useState("");
  const [createDb, setCreateDb] = useState(true);
  const [nodeDb, setNodeDb] = useState(false); // most Node.js apps bring their own
  const [type, setType] = useState<SiteType>("wordpress");
  const wordpress = type === "wordpress";
  const nodeApp = type === "node" || type === "shopify";
  const usesPhp = type !== "static" && !nodeApp;
  const node = useNodeVersions(nodeApp);
  const server = useSystemInfo(isAdmin && !usesPhp); // site logins see the RAM check on the App tab
  const [preset, setPreset] = useState<Preset>("shopify-app");
  const [nodeVersion, setNodeVersion] = useState(defaultNode);
  const [title, setTitle] = useState("");
  const [adminUser, setAdminUser] = useState("");
  const [adminEmail, setAdminEmail] = useState("");
  const [withSSL, setWithSSL] = useState(false);
  const [sslEmail, setSslEmail] = useState("");
  const certs = useCertificates();
  // The admin's Let's Encrypt address, as the SSL tab remembers it.
  useEffect(() => {
    if (certs.data?.email && !sslEmail) setSslEmail(certs.data.email);
  }, [certs.data, sslEmail]);
  const [withLogin, setWithLogin] = useState(false);
  const [loginUser, setLoginUser] = useState("");
  const [loginLimits, setLoginLimits] = useState(defaultLimits);
  const createUser = useCreateUser();

  // The installed PHP versions this type can run on; the newest by default.
  const versions = (php.data?.versions ?? []).filter((v) => type !== "laravel" || runsLaravel(v));
  const phpValue = versions.includes(phpVersion) ? phpVersion : (versions.at(-1) ?? "");

  const fullDomain = sub ? (label.trim() && parent.data ? `${label.trim().toLowerCase()}.${parent.data.domain}` : "") : domain.trim();
  const domainOk = sub ? label === "" || labelRe.test(label.trim()) : domain === "" || domainRe.test(domain.trim());

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate(
      {
        domain: fullDomain,
        aliases: sub ? [] : aliases.split(/[\s,]+/).filter(Boolean),
        username: sub ? undefined : username.trim() || undefined,
        kind: wordpress ? "php" : type === "shopify" ? "node" : type,
        php_version: usesPhp ? phpValue : undefined,
        app: nodeApp ? { node: nodeVersion, preset: type === "shopify" ? preset : undefined } : undefined,
        create_db: type === "php" ? createDb : nodeApp ? nodeDb : type !== "static",
        wordpress: wordpress ? { title: title.trim() || fullDomain, admin_user: adminUser.trim(), admin_email: adminEmail.trim() } : undefined,
        parent_site_id: sub ? parentId : undefined,
        ssl: withSSL ? { email: sslEmail.trim() } : undefined,
      },
      {
        onSuccess: (res) => {
          const go = (login?: SetupLink) => navigate(`/sites/${res.site_id}?job=${res.job_id}`, { state: login ? { login } : undefined });
          if (!withLogin || sub) return go();
          // The site row exists as soon as the job starts, so its login can be made right away.
          const user = loginUser.trim() || defaultUsername(domain.trim());
          createUser.mutate(
            { username: user, site_id: res.site_id, ...limitsBody(loginLimits) },
            { onSuccess: (r) => go({ username: r.user.username, setup_url: r.setup_url, expires_at: r.expires_at }), onError: () => go() },
          );
        },
      },
    );
  };

  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div>
        <Link to="/sites" className="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
          <ArrowLeft className="size-4" /> Sites
        </Link>
        <h1 className="text-2xl font-bold tracking-tight">{sub ? "Add subdomain" : "New site"}</h1>
        <p className="text-sm text-muted-foreground">
          {sub
            ? `A separate site on a subdomain of ${parent.data?.domain ?? "your site"}, with its own folder and nginx config. Point the subdomain's DNS to this server.`
            : "Each site gets its own Linux user, folder and nginx config, apart from the other sites."}
        </p>
      </div>

      <form onSubmit={onSubmit} className="flex flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle>Type</CardTitle>
          </CardHeader>
          <CardContent>
            <SiteTypePicker
              value={type}
              onChange={(t) => {
                setType(t);
                if (t === "shopify") setWithSSL(true); // Shopify opens apps on https:// only
              }}
            />
            {type === "shopify" && (
              <div className="mt-4 max-w-sm">
                <Field label="What is it?" htmlFor="preset">
                  <Select id="preset" value={preset} onChange={(e) => setPreset(e.target.value as Preset)}>
                    <option value="shopify-app">A Shopify app</option>
                    <option value="hydrogen">A Hydrogen storefront</option>
                  </Select>
                </Field>
              </div>
            )}
            {!usesPhp && server.data?.memory && (
              <div className="mt-4 flex flex-col gap-2">
                <p className="eyebrow">Can this server build it?</p>
                <BuildRamCheck ram={serverBuildRam(server.data)} />
                <p className="text-xs text-muted-foreground">Only building needs this much. You can always build on your computer and upload the result.</p>
              </div>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Site</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            {sub ? (
              <Field label="Subdomain" htmlFor="label" hint={!domainOk ? <span className="text-destructive">Letters, digits and dashes only, like blog</span> : undefined}>
                <div className="flex items-center gap-2">
                  <Input id="label" required autoFocus placeholder="blog" spellCheck={false} className="max-w-48" value={label} onChange={(e) => setLabel(e.target.value)} />
                  <span className="font-mono text-sm text-muted-foreground">.{parent.data?.domain ?? "…"}</span>
                </div>
              </Field>
            ) : (
              <>
                <Field label="Domain" htmlFor="domain" hint={!domainOk ? <span className="text-destructive">Enter a domain like example.com</span> : undefined}>
                  <Input id="domain" required autoFocus placeholder="example.com" spellCheck={false} value={domain} onChange={(e) => setDomain(e.target.value)} />
                </Field>
                <Field label="Aliases" htmlFor="aliases" hint="Optional. Other names for the same site, separated by spaces.">
                  <Input id="aliases" placeholder={domain ? `www.${domain.replace(/^www\./, "")}` : "www.example.com"} spellCheck={false} value={aliases} onChange={(e) => setAliases(e.target.value)} />
                </Field>
              </>
            )}
            <div className="grid gap-4 sm:grid-cols-2">
              {usesPhp && (
                <Field label="PHP version" htmlFor="php">
                  <Select id="php" required value={phpValue} onChange={(e) => setPhpVersion(e.target.value)} disabled={!php.data}>
                    {versions.map((v) => (
                      <option key={v} value={v}>
                        PHP {v}
                      </option>
                    ))}
                  </Select>
                </Field>
              )}
              {nodeApp && (
                <Field label="Node.js version" htmlFor="node" hint="You can change it later. The first site on a version downloads it (60 MB).">
                  <Select id="node" value={nodeVersion} onChange={(e) => setNodeVersion(e.target.value)}>
                    {(node.data?.versions ?? [{ major: defaultNode }]).map((v) => (
                      <option key={v.major} value={v.major}>
                        Node.js {v.major}
                      </option>
                    ))}
                  </Select>
                </Field>
              )}
              {!sub && (
                <Field label="Linux user" htmlFor="username" hint={type === "static" ? "Optional. Owns the files." : `Optional. Runs ${usesPhp ? "PHP" : "the app"} and owns the files.`}>
                  <Input id="username" placeholder={domain ? defaultUsername(domain) : "derived from the domain"} spellCheck={false} value={username} onChange={(e) => setUsername(e.target.value)} />
                </Field>
              )}
            </div>
            {usesPhp && php.data && versions.length === 0 && (
              <Notice tone="warning">
                {type === "laravel" ? "Laravel needs PHP 8.3 or newer, and this server doesn't have it yet." : "No PHP version is installed on this server."}
              </Notice>
            )}
          </CardContent>
        </Card>

        {wordpress && (
          <Card>
            <CardHeader>
              <CardTitle>WordPress</CardTitle>
            </CardHeader>
            <CardContent>
              <div className="grid gap-4 sm:grid-cols-2">
                <Field label="Site title" htmlFor="title">
                  <Input id="title" placeholder={fullDomain || "My site"} value={title} onChange={(e) => setTitle(e.target.value)} />
                </Field>
                <Field label="Admin username" htmlFor="admin_user">
                  <Input id="admin_user" required pattern="[a-z][a-z0-9_\-]{2,31}" title="3-32 lowercase letters, digits, _ or -" value={adminUser} onChange={(e) => setAdminUser(e.target.value)} />
                </Field>
                <Field label="Admin email" htmlFor="admin_email" hint="The admin password is generated and shown once.">
                  <Input id="admin_email" type="email" required value={adminEmail} onChange={(e) => setAdminEmail(e.target.value)} />
                </Field>
              </div>
            </CardContent>
          </Card>
        )}

        {(type === "php" || nodeApp) && (
          <Card>
            <CardHeader>
              <CardTitle>Database</CardTitle>
            </CardHeader>
            <CardContent>
              <Checkbox
                label="Create a MySQL database"
                description="A database and user for this site; the password is shown once."
                checked={nodeApp ? nodeDb : createDb}
                onChange={(e) => (nodeApp ? setNodeDb : setCreateDb)(e.target.checked)}
              />
            </CardContent>
          </Card>
        )}

        <Card>
          <CardHeader>
            <CardTitle>HTTPS</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <Checkbox
              label="Issue a free SSL certificate (Let's Encrypt)"
              description="Right after the site is created. The domain's DNS must already point to this server; if it doesn't yet, the site still works over HTTP and you can add SSL later on its SSL tab."
              checked={withSSL}
              onChange={(e) => setWithSSL(e.target.checked)}
            />
            {withSSL && (
              <div className="border-l-2 pl-4">
                <Field label="Let's Encrypt account email" htmlFor="ssl_email" hint="Registers the certificate with Let's Encrypt. It gets no expiry emails; for those, turn on email alerts in Settings.">
                  <Input id="ssl_email" type="email" required className="max-w-sm" value={sslEmail} onChange={(e) => setSslEmail(e.target.value)} />
                </Field>
              </div>
            )}
          </CardContent>
        </Card>

        {!sub && isAdmin && (
        <Card>
          <CardHeader>
            <CardTitle>Panel login</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <Checkbox
              label="Create a login for this site"
              description="For whoever runs the site: it sees only this site and its subdomains, with files and SFTP limited to its own folder. You get a one-time setup link to send them; they choose their own password."
              checked={withLogin}
              onChange={(e) => setWithLogin(e.target.checked)}
            />
            {withLogin && (
              <div className="flex flex-col gap-4 border-l-2 pl-4">
                <Field label="Username" htmlFor="login_user">
                  <Input id="login_user" className="max-w-sm" pattern="[a-z][a-z0-9_\-]{2,31}" title="3-32 lowercase letters, digits, _ or -" placeholder={domain ? defaultUsername(domain) : ""} spellCheck={false} value={loginUser} onChange={(e) => setLoginUser(e.target.value)} />
                </Field>
                <LimitsFields id="newlogin" value={loginLimits} onChange={setLoginLimits} />
              </div>
            )}
          </CardContent>
        </Card>
        )}

        <FormError message={create.error?.message} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={() => navigate(sub && isAdmin ? `/sites/${parentId}` : "/sites")}>
            Cancel
          </Button>
          <Button type="submit" disabled={create.isPending || createUser.isPending || !domainOk || (usesPhp && !phpValue) || (sub && !fullDomain)}>
            {create.isPending ? "Starting…" : sub ? "Add subdomain" : "Create site"}
          </Button>
        </div>
      </form>
    </div>
  );
}
