import { Database, Download, Link2, Plus, Trash2, Unlink, Upload } from "lucide-react";
import { type FormEvent, type ReactNode, useRef, useState } from "react";
import {
  useCreateDatabase,
  useDatabases,
  useExportDatabase,
  useImportDatabase,
  useLinkDatabase,
  useSiteDatabases,
  useUnlinkDatabase,
} from "@/api/databases";
import { useIsAdmin } from "@/api/auth";
import { downloadURL, useFileActions, useFiles } from "@/api/files";
import type { DatabaseRow, Site, SiteDatabaseRow } from "@/api/types";
import { DropDatabaseDialog } from "@/components/DropDatabaseDialog";
import { OneTimeSecrets } from "@/components/JobProgress";
import { ResetDBPassword } from "@/components/ResetDBPassword";
import { EmptyState, SiteShell } from "@/components/SiteShell";
import { Spinner } from "@/components/Spinner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Field, Select } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { formatBytes } from "@/lib/format";
import { FormError } from "./AuthShell";
import { JobButtonLabel, useJobFeedback } from "@/components/JobFeedback";

export function SiteDatabasePage() {
  return <SiteShell title="Database">{(site) => <DatabaseTab site={site} />}</SiteShell>;
}

function DatabaseTab({ site }: { site: Site }) {
  const dbs = useSiteDatabases(site.id);
  const isAdmin = useIsAdmin();
  const [creating, setCreating] = useState(false);
  // Secrets live only in this state: shown once, then dropped on dismiss.
  const [secrets, setSecrets] = useState<Record<string, string> | null>(null);

  if (dbs.isPending) return <Spinner />;
  if (dbs.error) return <p className="text-sm text-destructive">{dbs.error.message}</p>;

  const { databases, used, limit, name_prefix: prefix } = dbs.data;
  const layteSite = site.managed || site.adopted;
  const canDump = layteSite && site.status === "active" && databases.length > 0;
  const full = limit > 0 && used >= limit;
  const createButton = layteSite && (
    <Button size="sm" disabled={full} onClick={() => setCreating(true)}>
      <Plus /> Create database
    </Button>
  );
  return (
    <>
      {secrets && <OneTimeSecrets secrets={secrets} onDismiss={() => setSecrets(null)} />}
      <Card>
        <CardHeader>
          <CardTitle>Databases</CardTitle>
          {databases.length > 0 && createButton}
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {databases.length === 0 ? (
            <EmptyState icon={Database} title="No database for this site">
              {isAdmin && site.adopted && <LinkDatabase site={site} />}
              {layteSite ? (
                <>
                  {site.adopted
                    ? "You can also create a new, empty database."
                    : "Create a MySQL database, with a user of the same name, if this site needs one."}
                  <div className="mt-4">{createButton}</div>
                </>
              ) : (
                "Imported sites are read-only, so a database can't be added here."
              )}
            </EmptyState>
          ) : (
            <>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Database</TableHead>
                    <TableHead className="text-right">Size</TableHead>
                    <TableHead className="text-right">Actions</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {databases.map((db) => (
                    <DatabaseItem key={db.name} site={site} db={db} onSecrets={setSecrets} />
                  ))}
                </TableBody>
              </Table>
              <p className="text-xs text-muted-foreground">
                Connect to host <Mono>localhost</Mono> with a user named like the database. A password is shown once, when it's
                created or reset.
              </p>
            </>
          )}
          {limit > 0 && (
            <p className="text-xs text-muted-foreground">
              {used} of {limit} databases used by all your sites together.{" "}
              {full ? "Drop one you don't need, or ask your admin for more." : `You can create ${limit - used} more.`}
            </p>
          )}
        </CardContent>
      </Card>
      {layteSite && databases.length > 0 && <SwitchHelp site={site} />}
      {canDump && <DumpFiles site={site} databases={databases} />}
      {creating && <CreateDialog site={site} prefix={prefix} taken={databases} onClose={() => setCreating(false)} onCreated={setSecrets} />}
    </>
  );
}

/** Suggested name from the site user: lowercase, - → _, max 32 chars. */
function suggestName(site: Site, taken: DatabaseRow[]) {
  const n = (site.system_user || "").toLowerCase().replace(/-/g, "_").replace(/[^a-z0-9_]/g, "");
  if (!/^[a-z]/.test(n)) return "";
  const names = [n.slice(0, 32), ...[2, 3, 4, 5, 6, 7, 8, 9].map((i) => `${n.slice(0, 30)}_${i}`)];
  return names.find((x) => !taken.some((d) => d.name === x)) ?? "";
}

function CreateDialog({
  site,
  prefix,
  taken,
  onClose,
  onCreated,
}: {
  site: Site;
  prefix: string;
  taken: DatabaseRow[];
  onClose: () => void;
  onCreated: (s: Record<string, string>) => void;
}) {
  const create = useCreateDatabase();
  const [name, setName] = useState(() => (prefix ? "" : suggestName(site, taken)));
  const room = 32 - prefix.length;
  return (
    <Dialog open onClose={onClose} title="Create database">
      <form
        className="flex flex-col gap-4"
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          create.mutate(
            { name: prefix + name.trim(), site_id: site.id },
            {
              onSuccess: (r) => {
                onCreated(r.secrets);
                onClose();
              },
            },
          );
        }}
      >
        <p className="text-sm text-muted-foreground">
          An empty database for {site.domain}, with a user of the same name. The site keeps using its current database until you
          change its config.
        </p>
        <Field label="Name" htmlFor="new-db" hint="Lowercase letters, digits and _.">
          <div className="flex items-center gap-1">
            {prefix && <span className="shrink-0 font-mono text-sm text-muted-foreground">{prefix}</span>}
            <Input
              id="new-db"
              required
              autoComplete="off"
              className="font-mono"
              pattern={prefix ? "[a-z0-9_]+" : "[a-z][a-z0-9_]*"}
              title="Lowercase letters, digits and _"
              maxLength={room}
              placeholder={prefix ? "staging" : undefined}
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
        </Field>
        <FormError message={create.error?.message} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" disabled={create.isPending || !name.trim()}>
            Create
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

/** How to move the site to another database: its own config decides. */
function SwitchHelp({ site }: { site: Site }) {
  const where = site.wordpress ? (
    <>
      Set <Mono>DB_NAME</Mono>, <Mono>DB_USER</Mono> and <Mono>DB_PASSWORD</Mono> in <Mono>wp-config.php</Mono> (Files tab).
    </>
  ) : site.kind === "laravel" ? (
    <>
      Set <Mono>DB_DATABASE</Mono>, <Mono>DB_USERNAME</Mono> and <Mono>DB_PASSWORD</Mono> in <Mono>.env</Mono> (Files tab).
    </>
  ) : (
    "Set the new name, user and password in your site's own config."
  );
  return (
    <Card>
      <CardHeader>
        <CardTitle>Switch to another database</CardTitle>
      </CardHeader>
      <CardContent>
        <ol className="list-decimal space-y-1 pl-5 text-sm text-muted-foreground">
          <li>Create a database and keep its password.</li>
          <li>Export the current database, then import that file into the new one.</li>
          <li>{where}</li>
        </ol>
        <p className="mt-3 text-sm text-muted-foreground">To go back, put the old values back. The old database stays until you drop it.</p>
      </CardContent>
    </Card>
  );
}

/** Adopted sites: pick the existing database the site already uses (e.g. from wp-config.php). */
function LinkDatabase({ site }: { site: Site }) {
  const all = useDatabases().data?.databases;
  return all ? <LinkForm site={site} all={all} /> : null;
}

function LinkForm({ site, all }: { site: Site; all: DatabaseRow[] }) {
  const link = useLinkDatabase(site.id);
  const free = all.filter((d) => !d.system && !d.managed);
  const [name, setName] = useState(free[0]?.name ?? "");
  if (free.length === 0) return null;
  return (
    <div className="mb-6">
      Link the database this site already uses{site.wordpress && " (see DB_NAME in wp-config.php)"}. It's never dropped or
      changed by Layte Panel; you can export and import it here.
      <form
        className="mt-4 flex flex-wrap items-start justify-center gap-2"
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          link.mutate(name);
        }}
      >
        <Select aria-label="Existing database" className="w-56 font-mono" value={name} onChange={(e) => setName(e.target.value)}>
          {free.map((d) => (
            <option key={d.name} value={d.name}>
              {d.name}
            </option>
          ))}
        </Select>
        <Button type="submit" disabled={link.isPending || !name}>
          <Link2 /> Link database
        </Button>
      </form>
      <div className="mt-2">
        <FormError message={link.error?.message} />
      </div>
    </div>
  );
}

function DatabaseItem({ site, db, onSecrets }: { site: Site; db: SiteDatabaseRow; onSecrets: (s: Record<string, string>) => void }) {
  const exp = useExportDatabase();
  const job = useJobFeedback(`export-${db.name}`, `Exporting ${db.name}`);
  const unlink = useUnlinkDatabase();
  const isAdmin = useIsAdmin();
  const [dropOpen, setDropOpen] = useState(false);
  const layteSite = site.managed || site.adopted;
  // For other sites Layte can't see which database the code uses.
  const configKnown = site.wordpress || site.kind === "laravel";
  const error = exp.error?.message ?? unlink.error?.message;
  return (
    <TableRow>
      <TableCell>
        <span className="font-mono text-sm break-all">{db.name}</span>
        {db.in_use && (
          <Badge className="ml-2" title="The site's config names this database">
            in use
          </Badge>
        )}
        {db.main && (
          <Badge className="ml-2" title="Created with the site">
            main
          </Badge>
        )}
        {db.linked && (
          <Badge className="ml-2" title="Layte Panel didn't create it, so it never drops it">
            linked
          </Badge>
        )}
        {db.user !== db.name && (
          <p className="mt-1 text-xs text-muted-foreground">
            {db.user ? (
              <>
                User <Mono>{db.user}</Mono>
              </>
            ) : (
              "Its user is set in the site's own config."
            )}
          </p>
        )}
        <FormError message={error} />
      </TableCell>
      <TableCell className="text-right text-xs tabular-nums">{formatBytes(db.size)}</TableCell>
      <TableCell>
        <div className="flex justify-end gap-1 max-sm:flex-col max-sm:items-end">
          {layteSite && (!db.linked || db.wordpress) && (
            <ResetDBPassword db={db} onSecrets={onSecrets} variant="ghost" label="New password" />
          )}
          {layteSite && site.status === "active" && (
            <Button
              variant="ghost"
              size="sm"
              disabled={exp.isPending}
              aria-label={`Export ${db.name}`}
              title="Save the database as a .sql file in the site's tmp/ folder"
              onClick={() => exp.mutate(db.name, { onSuccess: job.start })}
            >
              <JobButtonLabel state={job.state}>
                <Download /> Export
              </JobButtonLabel>
            </Button>
          )}
          {db.linked && isAdmin && (
            <Button
              variant="ghost"
              size="sm"
              disabled={unlink.isPending}
              title="Layte forgets this database; it stays on the server unchanged"
              onClick={() => unlink.mutate(db.name)}
            >
              <Unlink /> Unlink
            </Button>
          )}
          {layteSite && !db.linked && (
            <Button
              variant="ghost"
              size="sm"
              className="text-destructive"
              aria-label={`Drop ${db.name}`}
              disabled={!db.can_drop}
              title={db.can_drop ? "Drop database" : "The site uses this database"}
              onClick={() => setDropOpen(true)}
            >
              <Trash2 />
            </Button>
          )}
        </div>
        <DropDatabaseDialog
          name={db.name}
          open={dropOpen}
          onClose={() => setDropOpen(false)}
          warning={configKnown ? undefined : "Layte can't see which database your code uses. Make sure it isn't this one."}
        />
      </TableCell>
    </TableRow>
  );
}

/** .sql files in the site's tmp/ folder: download, import, delete, upload. */
function DumpFiles({ site, databases }: { site: Site; databases: SiteDatabaseRow[] }) {
  // The data area: tmp/ in the site folder (Layte sites) or in the user's home (adopted).
  const files = useFiles(site.id, "tmp", "data");
  const fileActions = useFileActions(site.id, "data");
  const tmpDir = site.adopted ? `/home/${site.system_user}/tmp` : "tmp/ in the site folder";
  const [importPath, setImportPath] = useState<string | null>(null);
  const input = useRef<HTMLInputElement>(null);
  const dumps = (files.data?.entries ?? [])
    .filter((e) => e.type === "file" && e.name.endsWith(".sql"))
    .sort((a, b) => b.mtime.localeCompare(a.mtime));

  return (
    <Card>
      <CardHeader>
        <CardTitle>SQL files</CardTitle>
        <input
          ref={input}
          type="file"
          accept=".sql"
          className="hidden"
          onChange={(e) => {
            const picked = [...(e.target.files ?? [])];
            e.target.value = "";
            if (picked.length) fileActions.upload.mutate({ dir: "tmp", files: picked });
          }}
        />
        <Button variant="outline" size="sm" disabled={fileActions.upload.isPending} onClick={() => input.current?.click()}>
          <Upload /> {fileActions.upload.isPending ? "Uploading…" : "Upload .sql"}
        </Button>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <p className="text-sm text-muted-foreground">
          Exports and uploads are kept in <code className="font-mono">{tmpDir}</code>, which isn't served on the web. Uploads can be up to 256 MB. Delete old dumps once you no longer need them.
        </p>
        <FormError message={fileActions.upload.error?.message ?? fileActions.remove.error?.message} />
        {files.isPending ? (
          <Spinner />
        ) : files.error ? (
          <p className="text-sm text-destructive">{files.error.message}</p>
        ) : dumps.length === 0 ? (
          <p className="py-4 text-center text-sm text-muted-foreground">No .sql files yet. Export a database or upload a dump.</p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>File</TableHead>
                <TableHead className="text-right">Size</TableHead>
                <TableHead>Modified</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {dumps.map((f) => {
                const path = `tmp/${f.name}`;
                return (
                  <TableRow key={f.name}>
                    <TableCell className="font-mono text-xs break-all">{f.name}</TableCell>
                    <TableCell className="text-right text-xs tabular-nums">{formatBytes(f.size)}</TableCell>
                    <TableCell className="text-xs text-muted-foreground">{new Date(f.mtime).toLocaleString()}</TableCell>
                    <TableCell>
                      <div className="flex justify-end gap-1">
                        <a
                          href={downloadURL(site.id, path, "data")}
                          className="inline-flex h-8 items-center rounded-[10px] px-2.5 text-muted-foreground hover:text-primary"
                          aria-label={`Download ${f.name}`}
                          title="Download"
                        >
                          <Download className="size-4" />
                        </a>
                        <Button variant="ghost" size="sm" onClick={() => setImportPath(path)}>
                          Import
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          className="text-destructive"
                          aria-label={`Delete ${f.name}`}
                          disabled={fileActions.remove.isPending}
                          onClick={() => fileActions.remove.mutate({ path })}
                        >
                          <Trash2 />
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
        {importPath && <ImportDialog site={site} databases={databases} path={importPath} onClose={() => setImportPath(null)} />}
      </CardContent>
    </Card>
  );
}

function ImportDialog({
  site,
  databases,
  path,
  onClose,
}: {
  site: Site;
  databases: SiteDatabaseRow[];
  path: string;
  onClose: () => void;
}) {
  // With several databases the target is always a deliberate choice.
  const [target, setTarget] = useState(databases.length === 1 ? (databases[0]?.name ?? "") : "");
  const db = databases.find((d) => d.name === target);
  const imp = useImportDatabase();
  const job = useJobFeedback(`import-${target}`, `Importing into ${target}`);
  const [confirm, setConfirm] = useState("");
  return (
    <Dialog open onClose={onClose} title={target ? `Import into ${target}` : "Import"}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          imp.mutate(
            { name: target, path, confirm },
            {
              onSuccess: (r) => {
                onClose();
                job.start(r);
              },
            },
          );
        }}
      >
        {databases.length > 1 && (
          <Field label="Database" htmlFor="import-target">
            <Select
              id="import-target"
              required
              value={target}
              onChange={(e) => {
                setTarget(e.target.value);
                setConfirm("");
              }}
            >
              <option value="">Choose a database</option>
              {databases.map((d) => (
                <option key={d.name} value={d.name}>
                  {d.name}
                  {d.in_use ? " (in use by the site)" : d.main ? " (main)" : ""}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <p className="text-sm text-muted-foreground">
          Runs <code className="font-mono">{path}</code> against {target ? <code className="font-mono">{target}</code> : "the database you choose"}. Tables in the
          file replace the existing ones, and this can't be undone. Export first if you might need the current data. The
          import stops at the first error, and statements before it stay applied.
          {site.wordpress && " If the dump comes from another site, update the WordPress URLs afterwards."}
        </p>
        <Field label={`Type ${target || "its name"} to confirm`} htmlFor="import-confirm">
          <Input id="import-confirm" autoComplete="off" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
        </Field>
        <FormError message={imp.error?.message} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" className="bg-destructive hover:bg-destructive/90" disabled={!db || confirm !== target || imp.isPending}>
            Import
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

function Mono({ children }: { children: ReactNode }) {
  return <code className="font-mono text-xs">{children}</code>;
}
