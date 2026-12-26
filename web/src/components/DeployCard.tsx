import { GitBranch, KeyRound, Rocket, Save, Undo2 } from "lucide-react";
import { type FormEvent, useState } from "react";
import { useDeploy, useDeployKey, useRollBack, useSetAppSource } from "@/api/app";
import type { AppStatus, Deployed, Site } from "@/api/types";
import { FormError } from "@/pages/AuthShell";
import { CopyButton } from "./CopyButton";
import { JobButtonLabel, useJobFeedback } from "./JobFeedback";
import { Button } from "./ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "./ui/card";
import { Field } from "./ui/field";
import { Input } from "./ui/input";
import { Notice } from "./ui/notice";

const mono = "font-mono text-xs";

/** Below this, builds of bigger frameworks (Next.js, Nuxt) usually run out of RAM. */
const lowBuildMemory = 700;
const tinyBuildMemory = 400;

function describe(v: Deployed) {
  const when = v.at ? `, ${new Date(v.at * 1000).toLocaleString()}` : "";
  return `${v.commit ? `commit ${v.commit.slice(0, 7)}` : v.dir ? "a version from Git" : "uploaded files"}${when}`;
}

/** Deploy a static or Node.js site from a Git repository. */
export function DeployCard({ site, status }: { site: Site; status?: AppStatus }) {
  const app = site.app;
  const isStatic = site.kind === "static";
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
              onClick={() => confirm(`Go back to the previous version (${describe(app.previous)})?`) && rollBack.mutate(undefined, { onSuccess: rollBackJob.start })}
            >
              <JobButtonLabel state={rollBackJob.state}>
                <Undo2 /> Roll back
              </JobButtonLabel>
            </Button>
          )}
          <Button size="sm" disabled={busy || dirty || !saved.repo} onClick={() => deploy.mutate(undefined, { onSuccess: deployJob.start })}>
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
              Live: <span className="font-medium text-foreground">{describe(app.current)}</span>. Before it: {describe(app.previous)}.
            </>
          ) : (
            "Layte fetches the repository, installs its packages, runs its build script and puts the result live. If a step fails, the site stays as it is."
          )}
        </p>
        {saved.repo && status && status.build_memory_mb < lowBuildMemory && (
          <Notice tone="warning">
            A build can use about {status.build_memory_mb} MB of RAM now.{" "}
            {status.build_memory_mb < tinyBuildMemory
              ? "Most builds need more: installing the packages of a Vite project alone can take over 256 MB. Building on your computer and uploading the result is safer."
              : "Small projects fit, but bigger ones (Next.js, Nuxt) may need more."}{" "}
            If a build runs out, the site stays as it is.
          </Notice>
        )}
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
            ) : (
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
