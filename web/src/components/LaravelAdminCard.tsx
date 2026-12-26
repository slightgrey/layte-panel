import { ExternalLink, LayoutDashboard, UserPlus } from "lucide-react";
import { type FormEvent, useState } from "react";
import { useCreateLaravelAdmin, useLaravelAdmin } from "@/api/laravel";
import type { Site } from "@/api/types";
import { OneTimeSecrets } from "@/components/JobProgress";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import { FormError } from "@/pages/AuthShell";

const code = "font-mono text-xs";

/** Creates users for a Laravel site's Filament admin panel. */
export function LaravelAdminCard({ site }: { site: Site }) {
  const admin = useLaravelAdmin(site.id, site.status === "active");
  const create = useCreateLaravelAdmin(site.id);
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const made = create.data;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate({ name, email });
  };
  const done = () => {
    create.reset();
    setName("");
    setEmail("");
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <LayoutDashboard className="size-4" /> Admin panel
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {admin.error ? (
          <FormError message={admin.error.message} />
        ) : !admin.data ? (
          <p className="text-sm text-muted-foreground">{site.status === "active" ? "Checking…" : `The site is ${site.status}.`}</p>
        ) : !admin.data.filament ? (
          <p className="text-sm text-muted-foreground">
            Laravel has no admin page or login of its own.{" "}
            <a href="https://filamentphp.com/docs" target="_blank" rel="noreferrer" className="text-primary hover:underline">
              Filament
            </a>{" "}
            is a free one. Add it to the project on your computer and deploy it (App tab); then you can create your admin user here.
          </p>
        ) : made ? (
          <>
            {!made.allowed && (
              <Notice tone="warning">
                The user was created, but your project doesn't let them in: <code className={code}>canAccessPanel()</code> in{" "}
                <code className={code}>{made.model_file}</code> says no to this email address. Change it there, then deploy.
              </Notice>
            )}
            {made.url && (
              <a href={made.url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1.5 text-sm break-all text-primary hover:underline">
                Sign in at {made.url} <ExternalLink className="size-3.5 shrink-0" />
              </a>
            )}
            <OneTimeSecrets secrets={made.secrets} onDismiss={done} />
          </>
        ) : (
          <form onSubmit={onSubmit} className="flex flex-col gap-4">
            <p className="text-sm text-muted-foreground">
              This project has Filament. Create a user who can sign in to it; Layte makes the password and shows it once.
            </p>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="Name" htmlFor="admin_name">
                <Input id="admin_name" required maxLength={100} autoComplete="off" value={name} onChange={(e) => setName(e.target.value)} />
              </Field>
              <Field label="Email" htmlFor="admin_email">
                <Input id="admin_email" type="email" required autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} />
              </Field>
            </div>
            <FormError message={create.error?.message} />
            <Button type="submit" className="self-start" disabled={create.isPending}>
              <UserPlus /> {create.isPending ? "Creating…" : "Create admin user"}
            </Button>
          </form>
        )}
      </CardContent>
    </Card>
  );
}
