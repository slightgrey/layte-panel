import { ArrowLeft, ChevronRight, FileArchive, CornerLeftUp, Download, File, FileCode, Folder, FolderPlus, Home, Lock, Pencil, Save, Trash2, Upload } from "lucide-react";
import { type FormEvent, lazy, type ReactNode, Suspense, useEffect, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router";
import { downloadURL, useFileActions, useFileContent, useFiles } from "@/api/files";
import { useSite } from "@/api/sites";
import type { FileEntry } from "@/api/types";
import { languageFor } from "@/components/codeLanguages";
import { SFTPCard } from "@/components/SFTPCard";
import { filesLabel, SiteHeader, SiteJobCard } from "@/components/SiteShell";
import { Spinner } from "@/components/Spinner";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { formatBytes } from "@/lib/format";
import { cn } from "@/lib/utils";
import { FormError } from "./AuthShell";

// The code editor is big, so it loads only when a file is opened.
const CodeEditor = lazy(() => import("@/components/CodeEditor"));

const join = (dir: string, name: string) => (dir ? `${dir}/${name}` : name);
const editable = /\.(php|html?|css|js|mjs|cjs|jsx|vue|json|txt|md|xml|svg|ini|conf|htaccess|env|ya?ml|log|sql|csv|ts|tsx|twig|blade\.php)$/i;

export function SiteFilesPage() {
  const siteId = Number(useParams().id);
  const site = useSite(siteId);
  const [params, setParams] = useSearchParams();
  const dir = params.get("path") ?? (site.data?.managed ? (site.data.kind === "node" ? "app" : "public") : "");
  const files = useFiles(siteId, dir);
  const actions = useFileActions(siteId);
  const readOnly = files.data?.read_only ?? true;
  const [editing, setEditing] = useState<string | null>(null);
  const [renaming, setRenaming] = useState<FileEntry | null>(null);
  const [newFolder, setNewFolder] = useState(false);
  const uploadInput = useRef<HTMLInputElement>(null);
  const [picked, setPicked] = useState<{ dir: string; names: Set<string> }>({ dir, names: new Set() });
  // Only what is in the folder on screen: names go when the folder or its files change.
  const entries = files.data?.entries ?? [];
  const selected = picked.dir === dir ? entries.filter((e) => picked.names.has(e.name)).map((e) => e.name) : [];
  const isSelected = new Set(selected);
  const allSelected = entries.length > 0 && selected.length === entries.length;
  const select = (names: string[]) => setPicked({ dir, names: new Set(names) });
  const toggle = (name: string, on: boolean) => select(on ? [...selected, name] : selected.filter((n) => n !== name));

  const go = (p: string) => setParams(p ? { path: p } : { path: "" });
  const crumbs = dir.split("/").filter(Boolean);
  const atRoot = crumbs.length === 0;
  const up = () => go(crumbs.slice(0, -1).join("/"));
  const anyError = actions.upload.error ?? actions.remove.error ?? actions.mkdir.error ?? actions.unpack.error ?? actions.zip.error ?? actions.removeMany.error;

  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      {site.data && <SiteHeader site={site.data} />}
      {site.data && <SiteJobCard site={site.data} />}
      <div className="flex items-center gap-2">
        <h2 className="text-lg font-semibold tracking-tight">{site.data ? filesLabel(site.data) : "Files"}</h2>
        {readOnly && files.data && <Lock className="size-4 text-muted-foreground" aria-label="read-only" />}
        <span className="truncate font-mono text-xs text-muted-foreground">{files.data?.root}</span>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <Button variant="outline" size="sm" onClick={up} disabled={atRoot} aria-label="Back to the parent folder" title="Back to the parent folder">
          <ArrowLeft /> Back
        </Button>
        <nav aria-label="Folder" className="flex min-w-0 flex-wrap items-center gap-0.5 rounded-[12px] bg-card px-1.5 py-1 text-sm shadow-raised-sm">
          <Crumb current={atRoot} onClick={() => go("")}>
            <Home className="size-3.5" />
            {site.data?.domain ?? "root"}
          </Crumb>
          {crumbs.map((c, i) => (
            <span key={i} className="flex items-center gap-0.5">
              <ChevronRight className="size-3.5 text-muted-foreground" aria-hidden />
              <Crumb current={i === crumbs.length - 1} onClick={() => go(crumbs.slice(0, i + 1).join("/"))}>
                {c}
              </Crumb>
            </span>
          ))}
        </nav>
        {!readOnly && (
          <div className="ml-auto flex gap-2">
            <Button variant="outline" size="sm" onClick={() => setNewFolder(true)}>
              <FolderPlus /> New folder
            </Button>
            <Button size="sm" onClick={() => uploadInput.current?.click()} disabled={actions.upload.isPending}>
              <Upload /> {actions.upload.isPending ? "Uploading…" : "Upload"}
            </Button>
            <input
              ref={uploadInput}
              type="file"
              multiple
              hidden
              onChange={(e) => {
                const list = [...(e.target.files ?? [])];
                if (list.length) actions.upload.mutate({ dir, files: list });
                e.target.value = "";
              }}
            />
          </div>
        )}
      </div>
      {readOnly && files.data && (
        <p className="text-sm text-muted-foreground">This site was imported, so its files are read-only here. You can browse and download them.</p>
      )}
      <FormError message={anyError?.message} />

      <Card>
        <CardContent className="pt-4">
          {selected.length > 0 && (
            <div role="toolbar" aria-label="Selected files" className="mb-3 flex flex-wrap items-center gap-2 rounded-[12px] bg-background p-2 shadow-inset">
              <span className="px-2 text-sm font-medium" aria-live="polite">
                {selected.length} selected
              </span>
              <Button size="sm" disabled={actions.zip.isPending} onClick={() => actions.zip.mutate({ dir, names: allSelected ? [] : selected })}>
                <FileArchive /> {actions.zip.isPending ? "Preparing…" : "Download .zip"}
              </Button>
              {!readOnly && (
                <Button
                  variant="outline"
                  size="sm"
                  className="text-destructive"
                  disabled={actions.removeMany.isPending}
                  onClick={() => {
                    const list = selected.slice(0, 10).join("\n") + (selected.length > 10 ? `\n… and ${selected.length - 10} more` : "");
                    if (confirm(`Delete ${selected.length} item${selected.length > 1 ? "s" : ""}, and everything in the folders among them?\n\n${list}`))
                      actions.removeMany.mutate(selected.map((n) => join(dir, n)));
                  }}
                >
                  <Trash2 /> {actions.removeMany.isPending ? "Deleting…" : "Delete"}
                </Button>
              )}
              <Button variant="ghost" size="sm" className="ml-auto" onClick={() => select([])}>
                Clear
              </Button>
            </div>
          )}
          {files.isPending ? (
            <Spinner />
          ) : files.error ? (
            <p className="text-sm text-destructive">{files.error.message}</p>
          ) : files.data.entries.length === 0 ? (
            <>
              {!atRoot && <ParentRow onClick={up} />}
              <p className="py-8 text-center text-sm text-muted-foreground">This folder is empty.</p>
            </>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="w-8 pr-0">
                    <Tick
                      label="Select all"
                      checked={allSelected}
                      some={selected.length > 0 && !allSelected}
                      onChange={(on) => select(on ? entries.map((e) => e.name) : [])}
                    />
                  </TableHead>
                  <TableHead>Name</TableHead>
                  <TableHead className="text-right">Size</TableHead>
                  <TableHead>Modified</TableHead>
                  <TableHead className="text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {!atRoot && (
                  <TableRow>
                    <TableCell colSpan={5} className="py-1.5">
                      <ParentRow onClick={up} />
                    </TableCell>
                  </TableRow>
                )}
                {entries.map((e) => {
                  const p = join(dir, e.name);
                  const on = isSelected.has(e.name);
                  return (
                    <TableRow key={e.name} className={on ? "bg-primary/10" : undefined}>
                      <TableCell className="w-8 pr-0">
                        <Tick label={`Select ${e.name}`} checked={on} onChange={(v) => toggle(e.name, v)} />
                      </TableCell>
                      <TableCell>
                        {e.type === "dir" ? (
                          <button className="flex items-center gap-2 font-medium hover:underline" onClick={() => go(p)}>
                            <Folder className="size-4 text-primary" /> {e.name}
                          </button>
                        ) : (
                          <span className="flex items-center gap-2">
                            {editable.test(e.name) ? <FileCode className="size-4 text-muted-foreground" /> : <File className="size-4 text-muted-foreground" />}
                            {e.name}
                            {e.type === "symlink" && <span className="text-xs text-muted-foreground">(link)</span>}
                          </span>
                        )}
                      </TableCell>
                      <TableCell className="text-right text-xs tabular-nums">{e.type === "dir" ? "–" : formatBytes(e.size)}</TableCell>
                      <TableCell className="text-xs text-muted-foreground">{new Date(e.mtime).toLocaleString()}</TableCell>
                      <TableCell>
                        <div className="flex justify-end gap-0.5">
                          {e.type === "file" && editable.test(e.name) && (
                            <Button variant="ghost" size="sm" onClick={() => setEditing(p)} aria-label={`Edit ${e.name}`}>
                              <Pencil />
                            </Button>
                          )}
                          {e.type === "file" && (
                            <a href={downloadURL(siteId, p)} aria-label={`Download ${e.name}`} className="inline-flex size-8 items-center justify-center rounded-md hover:bg-muted [&_svg]:size-4">
                              <Download />
                            </a>
                          )}
                          {!readOnly && (
                            <>
                              {e.type === "file" && /\.zip$/i.test(e.name) && (
                                <Button
                                  variant="ghost"
                                  size="sm"
                                  disabled={actions.unpack.isPending}
                                  onClick={() => {
                                    if (confirm(`Unpack ${e.name} into this folder? Files with the same name are replaced.`))
                                      actions.unpack.mutate({ path: p, to: dir }, { onSuccess: (r) => setParams({ path: dir, job: r.job_id }) });
                                  }}
                                >
                                  <FileArchive /> Unpack
                                </Button>
                              )}
                              <Button variant="ghost" size="sm" onClick={() => setRenaming(e)}>
                                Rename
                              </Button>
                              <Button
                                variant="ghost"
                                size="sm"
                                className="text-destructive"
                                aria-label={`Delete ${e.name}`}
                                onClick={() => {
                                  if (confirm(`Delete ${e.name}${e.type === "dir" ? " and everything in it" : ""}?`)) actions.remove.mutate({ path: p });
                                }}
                              >
                                <Trash2 />
                              </Button>
                            </>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      <Editor key={editing ?? ""} siteId={siteId} path={editing} readOnly={readOnly} onClose={() => setEditing(null)} />
      <NameDialog
        open={newFolder}
        title="New folder"
        initial=""
        onClose={() => setNewFolder(false)}
        onSubmit={(name) => actions.mkdir.mutateAsync({ path: join(dir, name) })}
      />
      <NameDialog
        open={Boolean(renaming)}
        title={`Rename ${renaming?.name ?? ""}`}
        initial={renaming?.name ?? ""}
        onClose={() => setRenaming(null)}
        onSubmit={(name) => actions.rename.mutateAsync({ path: join(dir, renaming!.name), to: join(dir, name) })}
      />
      {site.data && (site.data.managed || site.data.adopted) && site.data.system_user && <SFTPCard site={site.data} />}
    </div>
  );
}

/** A tick box in the list; `some` shows the "part of it" dash. */
function Tick({ label, checked, some = false, onChange }: { label: string; checked: boolean; some?: boolean; onChange: (on: boolean) => void }) {
  return (
    <input
      type="checkbox"
      aria-label={label}
      title={label}
      className="block size-4 cursor-pointer accent-[var(--primary)]"
      checked={checked}
      ref={(el) => {
        if (el) el.indeterminate = some; // only settable from code
      }}
      onChange={(e) => onChange(e.target.checked)}
    />
  );
}

/** One breadcrumb step: a chip; the current folder is bold and blue. */
function Crumb({ current, onClick, children }: { current: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-current={current ? "location" : undefined}
      className={cn(
        "flex items-center gap-1.5 rounded-[9px] px-2 py-1 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
        current ? "font-semibold text-primary" : "text-foreground hover:bg-action hover:text-action-foreground",
      )}
    >
      {children}
    </button>
  );
}

/** ".." at the top of the list: back to the parent folder. */
function ParentRow({ onClick }: { onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="flex w-full items-center gap-2 rounded-[9px] px-1 py-1 text-left text-sm text-muted-foreground hover:text-primary"
    >
      <CornerLeftUp className="size-4" />
      <span className="font-mono">..</span>
      <span className="text-xs">Parent folder</span>
    </button>
  );
}

function NameDialog(props: { open: boolean; title: string; initial: string; onClose: () => void; onSubmit: (name: string) => Promise<unknown> }) {
  const [name, setName] = useState(props.initial);
  const [error, setError] = useState<string>();
  useEffect(() => {
    setName(props.initial);
    setError(undefined);
  }, [props.initial, props.open]);
  return (
    <Dialog open={props.open} onClose={props.onClose} title={props.title}>
      <form
        className="flex flex-col gap-4"
        onSubmit={async (e: FormEvent) => {
          e.preventDefault();
          try {
            await props.onSubmit(name.trim());
            props.onClose();
          } catch (err) {
            setError((err as Error).message);
          }
        }}
      >
        <Field label="Name" htmlFor="fm-name">
          <Input id="fm-name" required pattern="[^/\\]+" value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <FormError message={error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={props.onClose}>
            Cancel
          </Button>
          <Button type="submit">Save</Button>
        </div>
      </form>
    </Dialog>
  );
}

function Editor({ siteId, path, readOnly, onClose }: { siteId: number; path: string | null; readOnly: boolean; onClose: () => void }) {
  const file = useFileContent(siteId, path);
  const { save } = useFileActions(siteId);
  // null = unchanged since it was loaded.
  const [text, setText] = useState<string | null>(null);
  const [cursor, setCursor] = useState({ line: 1, col: 1 });
  const loaded = file.data?.content ?? "";
  const current = text ?? loaded;
  const dirty = !!file.data && current !== loaded;
  const doSave = () => {
    if (!readOnly && path && dirty && !save.isPending) save.mutate({ path, content: current });
  };
  const name = path?.split("/").pop() ?? "";
  const lang = languageFor(name)?.name ?? "Plain text";

  return (
    <Dialog wide open={Boolean(path)} onClose={() => (!dirty || confirm("Discard unsaved changes?")) && onClose()} title={path ?? ""}>
      {file.isPending ? (
        <Spinner />
      ) : file.error ? (
        <p className="text-sm text-destructive">{file.error.message}</p>
      ) : (
        <div className="flex flex-col gap-3">
          <div className="overflow-hidden rounded-[12px] border border-[#181a1f] bg-[#282c34] text-[#abb2bf] shadow-inset">
            {/* Tab bar */}
            <div className="flex items-center border-b border-[#181a1f] bg-[#21252b] text-xs">
              <div className="flex items-center gap-2 border-t-2 border-t-primary bg-[#282c34] px-3 py-2">
                <FileCode className="size-3.5 text-[#61afef]" />
                <span className="font-mono">{name}</span>
                {dirty && <span className="size-2 rounded-full bg-[#e5c07b]" title="Unsaved changes" />}
              </div>
              {readOnly && (
                <span className="ml-auto flex items-center gap-1 px-3 text-[#7f848e]">
                  <Lock className="size-3" /> Read-only
                </span>
              )}
            </div>
            <div className="h-[62vh]">
              <Suspense fallback={<div className="grid h-full place-items-center"><Spinner /></div>}>
                <CodeEditor
                  value={loaded}
                  filename={name}
                  readOnly={readOnly}
                  onChange={setText}
                  onSave={doSave}
                  onCursor={(line, col) => setCursor({ line, col })}
                />
              </Suspense>
            </div>
            {/* Status bar */}
            <div className="flex items-center gap-4 border-t border-[#181a1f] bg-[#21252b] px-3 py-1 font-mono text-[11px] text-[#7f848e]">
              <span>
                Ln {cursor.line}, Col {cursor.col}
              </span>
              <span className="ml-auto">{lang}</span>
              <span>UTF-8</span>
              {!readOnly && <span className="hidden sm:inline">Ctrl+S save · Ctrl+F find</span>}
            </div>
          </div>
          <FormError message={save.error?.message} />
          {!readOnly && (
            <div className="flex items-center justify-end gap-2">
              {save.isSuccess && !dirty && <span className="text-xs text-muted-foreground">Saved</span>}
              <Button disabled={!dirty || save.isPending} onClick={doSave}>
                <Save /> Save
              </Button>
            </div>
          )}
        </div>
      )}
    </Dialog>
  );
}
