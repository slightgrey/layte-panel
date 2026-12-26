import { AppWindow, FolderOpen, Hammer, Play, RotateCcw, Save, Square, Trash2 } from "lucide-react";
import { type FormEvent, type ReactNode, useState } from "react";
import { Link } from "react-router";
import { type AppOp, useAppStatus, useControlApp, useInstallApp, useNodeVersions, useSetApp, useSetAppVariables } from "@/api/app";
import type { AppStatus, Site } from "@/api/types";
import { BuildRamCheck, buildRam, confirmBuild } from "@/components/BuildRamCheck";
import { DeployCard } from "@/components/DeployCard";
import { JobButtonLabel, useJobFeedback } from "@/components/JobFeedback";
import { presetVariables, ShopifyGuide } from "@/components/ShopifyGuide";
import { EmptyState, SiteShell } from "@/components/SiteShell";
import { Spinner } from "@/components/Spinner";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox, Field, Select } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import { parseDotenv } from "@/lib/dotenv";
import { formatBytes } from "@/lib/format";
import { FormError } from "./AuthShell";

const mono = "font-mono text-xs";

/** /sites/:id/app: static, Node.js and Laravel sites. */
export function SiteAppPage() {
  return (
    <SiteShell title="App">
      {(site) =>
        site.kind === "node" ? (
          <NodeApp site={site} />
        ) : site.kind === "static" ? (
          <StaticSettings key={String(site.app.spa)} site={site} />
        ) : site.kind === "laravel" ? (
          <LaravelApp site={site} />
        ) : (
          <Card>
            <CardContent className="pt-6">
              <EmptyState icon={AppWindow} title="This site runs on PHP">
                The App tab is for static, Node.js and Laravel sites.
              </EmptyState>
            </CardContent>
          </Card>
        )
      }
    </SiteShell>
  );
}

function LaravelApp({ site }: { site: Site }) {
  const status = useAppStatus(site.id, site.status === "active");
  return (
    <>
      <DeployCard site={site} status={status.data} />
      <Card>
        <CardHeader>
          <CardTitle>What a deploy changes</CardTitle>
          <Link to={`/sites/${site.id}/files`} className="inline-flex items-center gap-1.5 text-sm text-primary hover:underline">
            <FolderOpen className="size-4" /> Open the site's folder
          </Link>
        </CardHeader>
        <CardContent className="flex flex-col gap-3 text-sm text-muted-foreground">
          <p>
            <span className="font-medium text-foreground">Stays:</span> <code className={mono}>.env</code>, <code className={mono}>storage/</code> with its uploads
            and logs, and the data in the database. Settings your project needs go into <code className={mono}>.env</code> here, not into the repository.
          </p>
          <p>
            <span className="font-medium text-foreground">Is replaced:</span> everything else that is in the repository, such as <code className={mono}>app/</code> and{" "}
            <code className={mono}>public/</code>. Keep uploads in <code className={mono}>storage/app/public</code>: files saved straight into{" "}
            <code className={mono}>public/</code> are gone after a deploy.
          </p>
          <p>
            <span className="font-medium text-foreground">Database:</span> new migrations run on each deploy, and Roll back doesn't undo them. The first deploy also
            clears away the empty tables of the project Layte created, unless anything is stored in them. Visitors see Laravel's maintenance page for a few
            seconds.
          </p>
        </CardContent>
      </Card>
    </>
  );
}

function StaticSettings({ site }: { site: Site }) {
  const set = useSetApp(site.id);
  const job = useJobFeedback(`app-settings-${site.id}`, "Saving the settings");
  const [spa, setSpa] = useState(Boolean(site.app.spa));
  const status = useAppStatus(site.id, site.status === "active");
  return (
    <>
      <DeployCard site={site} status={status.data} />
      <Card>
        <CardHeader>
          <CardTitle>Or upload your files</CardTitle>
          <FilesLink site={site} path="public" />
        </CardHeader>
        <CardContent className="flex flex-col gap-2 text-sm text-muted-foreground">
          <p>
            Build the app on your computer (<code className={mono}>npm run build</code>), then upload what is <em>inside</em> the build
            folder (<code className={mono}>dist</code>, <code className={mono}>build</code> or <code className={mono}>out</code>) to{" "}
            <code className={mono}>public/</code>. A .zip is quickest: upload it there and press Unpack.
          </p>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>Settings</CardTitle>
        </CardHeader>
        <CardContent>
          <form
            className="flex flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault();
              set.mutate({ spa }, { onSuccess: job.start });
            }}
          >
            <Checkbox
              label="Single-page app"
              description="Addresses that aren't a file open index.html, so the app's own pages work when visitors open or reload them. Turn it off for a plain HTML site: unknown addresses then answer 404."
              checked={spa}
              onChange={(e) => setSpa(e.target.checked)}
            />
            <FormError message={set.error?.message} />
            <div>
              <Button type="submit" size="sm" disabled={spa === Boolean(site.app.spa) || set.isPending || job.working || site.status !== "active"}>
                <JobButtonLabel state={job.state}>
                  <Save /> Save
                </JobButtonLabel>
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>
      {site.app.repo && status.data && <VariablesCard site={site} names={status.data.variables} />}
    </>
  );
}

function FilesLink({ site, path }: { site: Site; path: string }) {
  return (
    <Link to={`/sites/${site.id}/files?path=${path}`} className="inline-flex items-center gap-1.5 text-sm text-primary hover:underline">
      <FolderOpen className="size-4" /> Open {path}/
    </Link>
  );
}

function NodeApp({ site }: { site: Site }) {
  const status = useAppStatus(site.id, site.status === "active");
  if (site.status !== "active") return <p className="text-sm text-muted-foreground">The site is {site.status}.</p>;
  if (status.isPending) return <Spinner />;
  if (status.error) return <p className="text-sm text-destructive">{status.error.message}</p>;
  return (
    <>
      <StatusCard site={site} status={status.data} />
      {site.app.preset && <ShopifyGuide site={site} />}
      <DeployCard site={site} status={status.data} />
      <CodeCard site={site} status={status.data} />
      <SettingsCard key={`${site.app.node} ${site.app.start} ${site.app.memory_mb}`} site={site} />
      <VariablesCard site={site} names={status.data.variables} />
    </>
  );
}

/** What the state means, in the user's words. */
function describe(s: AppStatus): { variant: BadgeProps["variant"]; text: string; problem?: string } {
  const why = s.result === "oom-kill" ? "It used more RAM than its limit allows." : `It ended with exit code ${s.exit_status ?? 0}.`;
  switch (s.state) {
    case "active":
      return s.http_status ? { variant: "success", text: "running" } : { variant: "warning", text: "not answering", problem: "The app runs, but doesn't answer on its port. It must listen on the port in the PORT variable." };
    case "activating":
      return { variant: "warning", text: "restarting", problem: `The app stopped, and is started again. ${why}` };
    case "failed":
      return { variant: "danger", text: "crashed", problem: `The app keeps stopping, so it isn't started again by itself. ${why}` };
  }
  return { variant: "neutral", text: "stopped" };
}

function StatusCard({ site, status: s }: { site: Site; status: AppStatus }) {
  const control = useControlApp(site.id);
  const d = describe(s);
  const outdated = s.node_version !== "" && s.node_latest !== undefined && s.node_latest !== "" && s.node_version !== s.node_latest;
  const button = (op: AppOp, label: string, icon: ReactNode) => <ControlButton site={site} op={op} label={label} icon={icon} control={control} />;
  const on = s.state !== "inactive";
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <AppWindow className="size-4" /> Node.js app <Badge variant={d.variant}>{d.text}</Badge>
        </CardTitle>
        <div className="flex flex-wrap gap-2">
          {on ? button("restart", "Restart", <RotateCcw />) : button("start", "Start", <Play />)}
          {on && button("stop", "Stop", <Square />)}
        </div>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {d.problem && (
          <Notice tone={d.variant === "danger" ? "danger" : "warning"}>
            {d.problem}{" "}
            <Link to={`/sites/${site.id}/logs?log=app`} className="font-medium underline">
              See its log
            </Link>
          </Notice>
        )}
        {s.exposed && (
          <Notice tone="warning">
            The app listens on every address of this server, so visitors could reach port {site.app.port} without nginx and HTTPS, unless the firewall blocks
            it. Make it listen on <code className={mono}>127.0.0.1</code> (the HOST variable).
          </Notice>
        )}
        {outdated && (
          <Notice action={button("update", "Update", <RotateCcw />)}>
            Node.js {s.node_latest} is available; the app runs on {s.node_version}. Updating restarts the app.
          </Notice>
        )}
        <dl className="grid grid-cols-2 gap-4 text-sm sm:grid-cols-4">
          <Stat label="RAM">{s.memory_bytes ? `${formatBytes(s.memory_bytes)} of ${site.app.memory_mb} MB` : "–"}</Stat>
          <Stat label="Node.js">{s.node_version || "–"}</Stat>
          <Stat label="Home page">{s.http_status ? `HTTP ${s.http_status}` : "–"}</Stat>
          <Stat label="Running since">{s.since ? new Date(s.since).toLocaleString() : "–"}</Stat>
        </dl>
        <FormError message={control.error?.message} />
      </CardContent>
    </Card>
  );
}

function ControlButton({ site, op, label, icon, control }: { site: Site; op: AppOp; label: string; icon: ReactNode; control: ReturnType<typeof useControlApp> }) {
  const doing = { start: "Starting the app", stop: "Stopping the app", restart: "Restarting the app", update: "Updating Node.js" }[op];
  const job = useJobFeedback(`app-${op}-${site.id}`, doing);
  return (
    <Button size="sm" variant="outline" disabled={control.isPending || job.working} onClick={() => control.mutate(op, { onSuccess: job.start })}>
      <JobButtonLabel state={job.state}>
        {icon} {label}
      </JobButtonLabel>
    </Button>
  );
}

function Stat({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="font-medium tabular-nums">{children}</dd>
    </div>
  );
}

function CodeCard({ site, status }: { site: Site; status: AppStatus }) {
  const ram = buildRam(status)!;
  const install = useInstallApp(site.id);
  const job = useJobFeedback(`app-install-${site.id}`, "Installing the packages");
  const [build, setBuild] = useState(false);
  return (
    <Card>
      <CardHeader>
        <CardTitle>Or upload your code</CardTitle>
        <FilesLink site={site} path="app" />
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <p className="text-sm text-muted-foreground">
          Upload your project to <code className={mono}>app/</code>, so that <code className={mono}>package.json</code> is right inside it. Leave out{" "}
          <code className={mono}>node_modules</code>: the button below installs the packages here. A .zip is quickest: upload it and press Unpack.
        </p>
        {site.app.current.dir && (
          <Notice>
            The site runs a version from Git now. This button switches it to the files in <code className={mono}>app/</code>.
          </Notice>
        )}
        <Checkbox
          label="Also run the build script"
          description="For Next.js, Nuxt, TypeScript and others that need npm run build. It can take a few minutes and a lot of RAM."
          checked={build}
          onChange={(e) => setBuild(e.target.checked)}
        />
        {build && <BuildRamCheck ram={ram} />}
        <FormError message={install.error?.message} />
        <div>
          <Button size="sm" disabled={install.isPending || job.working} onClick={() => (!build || confirmBuild(ram)) && install.mutate(build, { onSuccess: job.start })}>
            <JobButtonLabel state={job.state}>
              <Hammer /> {build ? "Install packages, build and restart" : "Install packages and restart"}
            </JobButtonLabel>
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

const memoryChoices = [128, 256, 512, 768, 1024, 1536, 2048, 4096];

function SettingsCard({ site }: { site: Site }) {
  const app = site.app;
  const versions = useNodeVersions();
  const set = useSetApp(site.id);
  const job = useJobFeedback(`app-settings-${site.id}`, "Saving the app's settings");
  const [node, setNode] = useState(app.node ?? "");
  const [start, setStart] = useState(app.start ?? "");
  const [memory, setMemory] = useState(app.memory_mb ?? 512);
  const dirty = node !== app.node || start.trim() !== app.start || memory !== app.memory_mb;
  const eol = versions.data?.versions.find((v) => v.major === node)?.eol;
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    set.mutate({ node, start: start.trim(), memory_mb: memory }, { onSuccess: job.start });
  };
  return (
    <Card>
      <CardHeader>
        <CardTitle>Settings</CardTitle>
      </CardHeader>
      <CardContent>
        <form onSubmit={onSubmit} className="flex flex-col gap-4">
          <div className="grid gap-4 sm:grid-cols-3">
            <Field label="Node.js version" htmlFor="node" hint={eol && `Security updates until ${new Date(eol).toLocaleDateString()}.`}>
              <Select id="node" value={node} onChange={(e) => setNode(e.target.value)}>
                {(versions.data?.versions ?? [{ major: node, version: node, eol: "" }]).map((v) => (
                  <option key={v.major} value={v.major}>
                    Node.js {v.major}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label="Start command" htmlFor="start" hint="A script from package.json (start) or a file (server.js).">
              <Input id="start" required spellCheck={false} className="font-mono" value={start} onChange={(e) => setStart(e.target.value)} />
            </Field>
            <Field label="RAM limit" htmlFor="memory" hint="Over it, the app is stopped and started again.">
              <Select id="memory" value={memory} onChange={(e) => setMemory(Number(e.target.value))}>
                {[...new Set([...memoryChoices, memory])]
                  .sort((a, b) => a - b)
                  .map((m) => (
                    <option key={m} value={m}>
                      {m} MB
                    </option>
                  ))}
              </Select>
            </Field>
          </div>
          <p className="text-xs text-muted-foreground">
            The app must listen on <code className={mono}>process.env.PORT</code> (here {app.port}); nginx passes visitors on to it. If it doesn't start with new
            settings, the previous ones come back.
          </p>
          <FormError message={set.error?.message} />
          <div>
            <Button type="submit" size="sm" disabled={!dirty || set.isPending || job.working}>
              <JobButtonLabel state={job.state}>
                <Save /> Save and restart
              </JobButtonLabel>
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}

function VariablesCard({ site, names }: { site: Site; names: string[] }) {
  const set = useSetAppVariables(site.id);
  const job = useJobFeedback(`app-variables-${site.id}`, "Saving the variables");
  // A Shopify site starts with the names it needs; the ones left empty aren't saved.
  const wanted = site.app.preset ? presetVariables[site.app.preset].filter((n) => !names.includes(n)) : [];
  const [text, setText] = useState(wanted.map((n) => (n === "SHOPIFY_APP_URL" ? `${n}=https://${site.domain}` : `${n}=`)).join("\n"));
  const { vars, problems } = parseDotenv(text);
  for (const n of wanted) if (vars[n] === "") delete vars[n];
  const count = Object.keys(vars).length;
  const busy = set.isPending || job.working;
  const isStatic = site.kind === "static";
  return (
    <Card>
      <CardHeader>
        <CardTitle>{isStatic ? "Build variables" : "Environment variables"}</CardTitle>
        <span className="text-xs text-muted-foreground">values are never shown again</span>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {isStatic && (
          <p className="text-sm text-muted-foreground">
            The next deploy builds with these. What a build puts into the site's files can be read by every visitor, so don't use secrets.
          </p>
        )}
        {names.length > 0 ? (
          <ul className="divide-y">
            {names.map((n) => (
              <li key={n} className="flex items-center gap-3 py-1.5">
                <span className="min-w-0 flex-1 truncate font-mono text-sm">{n}</span>
                <span className="font-mono text-xs text-muted-foreground" aria-hidden="true">
                  ••••••
                </span>
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-destructive"
                  aria-label={`Delete ${n}`}
                  disabled={busy}
                  onClick={() => confirm(isStatic ? `Delete ${n}?` : `Delete ${n}? The app restarts without it.`) && set.mutate({ remove: [n] }, { onSuccess: job.start })}
                >
                  <Trash2 />
                </Button>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-muted-foreground">
            {isStatic
              ? "No variables yet. The build can read them, like VITE_API_URL."
              : "No variables yet. Put passwords and API keys here instead of in the code."}
          </p>
        )}
        <form
          className="flex flex-col gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            set.mutate(
              { set: vars },
              {
                onSuccess: (r) => {
                  setText("");
                  job.start(r);
                },
              },
            );
          }}
        >
          <Field
            label="Add or change"
            htmlFor="vars"
            hint={
              problems.length > 0 ? (
                <span className="text-destructive">Line {problems.join(", ")}: write NAME=value</span>
              ) : (
                "One NAME=value per line; you can paste a whole .env file. A name that exists gets the new value."
              )
            }
          >
            <textarea
              id="vars"
              rows={Math.max(4, wanted.length)}
              spellCheck={false}
              autoComplete="off"
              placeholder={"API_KEY=…\nDATABASE_URL=mysql://…"}
              className="w-full rounded-[12px] bg-background px-3 py-2 font-mono text-sm shadow-inset focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              value={text}
              onChange={(e) => setText(e.target.value)}
            />
          </Field>
          <FormError message={set.error?.message} />
          <div>
            <Button type="submit" size="sm" disabled={count === 0 || problems.length > 0 || busy}>
              <JobButtonLabel state={job.state}>
                <Save /> {isStatic ? "Save" : "Save and restart"}
              </JobButtonLabel>
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
