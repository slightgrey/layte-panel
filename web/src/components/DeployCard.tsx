import { GitBranch, KeyRound, Rocket, Save, Undo2 } from "lucide-react";
import { type FormEvent, useState } from "react";
import { useDeploy, useDeployKey, useRollBack, useSetAppSource } from "@/api/app";
import type { AppStatus, Deployed, Site } from "@/api/types";
import { FormError } from "@/pages/AuthShell";
import { BuildRamCheck, buildRam, confirmBuild } from "./BuildRamCheck";
import { CopyButton } from "./CopyButton";
import { JobButtonLabel, useJobFeedback } from "./JobFeedback";
import { Button } from "./ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "./ui/card";
import { Field } from "./ui/field";
import { Input } from "./ui/input";

const mono = "font-mono text-xs";

function describe(v: Deployed, laravel = false) {
  const when = v.at ? `, ${new Date(v.at * 1000).toLocaleString()}` : "";
  return `${v.commit ? `commit ${v.commit.slice(0, 7)}` : v.dir ? "a version from Git" : laravel ? "the project from before the first deploy" : "uploaded files"}${when}`;
}

/** Deploy a static, Node.js or Laravel site from a Git repository. */
export function DeployCard({ site, status }: { site: Site; status?: AppStatus }) {
  const app = site.app;
  const isStatic = site.kind === "static";
  const isLaravel = site.kind === "laravel";
  const save = useSetAppSource(site.id);
  const deploy = useDeploy(site.id);
  const rollBack = useRollBack(site.id);
  const deployJob = useJobFeedback(`app-deploy-${site.id}`, "Deploying");
  const rollBackJob = useJobFeedback(`app-rollback-${site.id}`, "Rolling back");
  const saved = { repo: app.repo ?? "", branch: app.branch ?? "", subdir: app.subdir ?? "", output: app.output ?? "", setup: app.setup ?? "" };
  const [form, setForm] = useState(saved);
  const set = (k: keyof typeof form) => (e: { target: { value: string } }) => setForm((f) => ({ ...f, [k]: e.target.value }));
  const dirty = (Object.keys(saved) as (keyof typeof saved)[]).some((k) => form[k].trim() !== saved[k]);
  const busy = save.isPending || deploy.isPending || rollBack.isPending || deployJob.working || rollBackJob.working || site.status !== "active";
  const ram = buildRam(status, isLaravel);
  const confirmDeploy = () =>
    confirmBuild(ram) &&
    (!isLaravel ||
      Boolean(app.can_roll_back) ||
      confirm("The first deploy replaces the project in the site's folder with the one from the repository. Its .env and storage/ stay. Roll back brings the old project back.\n\nDeploy?"));
  const confirmRollBack = () =>
    confirm(`Go back to the previous version (${describe(app.previous, isLaravel)})?${isLaravel ? " The database stays as it is: migrations aren't undone." : ""}`);
  const ssh = form.repo.trim().startsWith("git@");
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(form, { onSuccess: (s) => setForm({ repo: s.app.repo ?? "", branch: s.app.branch ?? "", subdir: s.app.subdir ?? "", output: s.app.output ?? "", setup: s.app.setup ?? "" }) });
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <GitBranch className="size-4" /> Deploy from Git
        </CardTitle>
        <div className="flex flex-wrap gap-2">
          {app.can_roll_back && (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => confirmRollBack() && rollBack.mutate(undefined, { onSuccess: rollBackJob.start })}
            >
              <JobButtonLabel state={rollBackJob.state}>
                <Undo2 /> Roll back
              </JobButtonLabel>
            </Button>
          )}
          <Button size="sm" disabled={busy || dirty || !saved.repo} onClick={() => confirmDeploy() && deploy.mutate(undefined, { onSuccess: deployJob.start })}>
            <JobButtonLabel state={deployJob.state}>
              <Rocket /> Deploy
            </JobButtonLabel>
          </Button>
        </div>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <p className="text-sm text-muted-foreground">
          {app.can_roll_back ? (
            <>
              Live: <span className="font-medium text-foreground">{describe(app.current, isLaravel)}</span>. Before it: {describe(app.previous, isLaravel)}.
            </>
          ) : isLaravel ? (
            "Layte fetches the repository, installs its packages with Composer, builds its assets if it has any, and runs the migrations. If a step fails, the version that was live stays or comes back."
          ) : (
            "Layte fetches the repository, installs its packages, runs its build script and puts the result live. If a step fails, the site stays as it is."
          )}
        </p>
        {ram && <BuildRamCheck ram={ram} />}
        <form onSubmit={onSubmit} className="flex flex-col gap-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Repository" htmlFor="repo" hint="https://… for a public one, git@… for a private one.">
              <Input id="repo" spellCheck={false} className="font-mono" placeholder="https://github.com/you/project.git" value={form.repo} onChange={set("repo")} />
            </Field>
            <Field label="Branch" htmlFor="branch" hint="Empty: the repository's default branch.">
              <Input id="branch" spellCheck={false} className="font-mono" placeholder="main" value={form.branch} onChange={set("branch")} />
            </Field>
            <Field label="Subfolder" htmlFor="subdir" hint="Only if the project isn't at the top of the repository.">
              <Input id="subdir" spellCheck={false} className="font-mono" placeholder="apps/web" value={form.subdir} onChange={set("subdir")} />
            </Field>
            {isStatic ? (
              <Field label="Build folder" htmlFor="output" hint="Empty: Layte finds it (dist, build, out…).">
                <Input id="output" spellCheck={false} className="font-mono" placeholder="dist" value={form.output} onChange={set("output")} />
              </Field>
            ) : isLaravel ? null : (
              <Field label="Setup script" htmlFor="setup" hint="Optional. A package.json script that runs before each new version starts, like database migrations.">
                <Input id="setup" spellCheck={false} className="font-mono" placeholder="migrate" value={form.setup} onChange={set("setup")} />
              </Field>
            )}
          </div>
          {ssh && <DeployKey site={site} publicKey={status?.deploy_key} />}
          <FormError message={(save.error ?? deploy.error ?? rollBack.error)?.message} />
          <div>
            <Button type="submit" size="sm" variant="outline" disabled={!dirty || busy}>
              <Save /> Save repository
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}

function DeployKey({ site, publicKey }: { site: Site; publicKey?: string }) {
  const create = useDeployKey(site.id);
  const key = publicKey ?? create.data?.public_key;
  return (
    <div className="flex flex-col gap-2 rounded-[14px] p-4 text-sm shadow-inset">
      <p className="flex items-center gap-2 font-medium">
        <KeyRound className="size-4" /> Deploy key
      </p>
      {key ? (
        <>
          <p className="text-muted-foreground">
            Add this key to the repository. On GitHub: Settings → Deploy keys → Add deploy key, without write access. It only opens that one repository.
          </p>
          <div className="flex items-start gap-2">
            <code className={`${mono} min-w-0 flex-1 break-all`}>{key}</code>
            <CopyButton text={key} />
          </div>
        </>
      ) : (
        <>
          <p className="text-muted-foreground">A private repository lets this site in with a key of its own.</p>
          <FormError message={create.error?.message} />
          <div>
            <Button type="button" size="sm" variant="outline" disabled={create.isPending} onClick={() => create.mutate()}>
              <KeyRound /> Create the key
            </Button>
          </div>
        </>
      )}
    </div>
  );
}
