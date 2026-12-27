import { ArrowUpCircle, Check, ExternalLink, LoaderCircle, RefreshCw } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { formatVersion } from "@/api/health";
import { useCheckPanelUpdate, usePanelUpdate, useStartPanelUpdate } from "@/api/panelUpdate";
import type { PanelUpdate } from "@/api/types";
import { Spinner } from "@/components/Spinner";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog } from "@/components/ui/dialog";
import { Notice, progressFrame } from "@/components/ui/notice";
import { cn } from "@/lib/utils";
import { FormError } from "@/pages/AuthShell";

/** Settings: the installed version, check for a newer one, and update to it. */
export function PanelUpdateCard({ reload = () => window.location.reload() }: { reload?: () => void }) {
  const status = usePanelUpdate();
  const check = useCheckPanelUpdate();
  const [confirm, setConfirm] = useState(false);
  const u = status.data;
  const running = u?.last?.status === "running";

  // When the update we watched succeeds, load the new version's UI.
  const watched = useRef(false);
  const succeeded = u?.last?.status === "succeeded";
  useEffect(() => {
    if (running) watched.current = true;
    else if (watched.current) {
      watched.current = false;
      if (succeeded) reload();
    }
  }, [running, succeeded, reload]);

  return (
    <Card className={cn(running && progressFrame)}>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ArrowUpCircle className="size-4" /> Layte Panel updates
        </CardTitle>
        {u?.supported && !running && (
          <Button variant="outline" size="sm" disabled={check.isPending} onClick={() => check.mutate()}>
            <RefreshCw className={cn(check.isPending && "animate-spin")} /> {check.isPending ? "Checking…" : "Check for updates"}
          </Button>
        )}
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {!u ? (
          status.error ? <p className="text-sm text-destructive">{status.error.message}</p> : <Spinner />
        ) : (
          <>
            <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1 text-sm">
              <dt className="text-muted-foreground">Installed</dt>
              <dd className="font-mono">{formatVersion(u.current)}</dd>
              {u.latest && (
                <>
                  <dt className="text-muted-foreground">Latest</dt>
                  <dd className="flex flex-wrap items-center gap-x-3">
                    <span className="font-mono">{formatVersion(u.latest.version)}</span>
                    <span className="text-muted-foreground">{new Date(u.latest.published_at).toLocaleDateString()}</span>
                    <a href={u.latest.url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-primary hover:underline">
                      Release notes <ExternalLink className="size-3" />
                    </a>
                  </dd>
                </>
              )}
            </dl>
            {running ? (
              <div className="flex items-center gap-3 text-sm" role="status">
                <LoaderCircle className="size-4 shrink-0 animate-spin text-primary" />
                <span>
                  {status.isError || status.failureCount > 0 ? "The panel is restarting" : (u.last?.step ?? "Updating")}… Your sites keep running. This page
                  reloads when it's done.
                </span>
              </div>
            ) : (
              <>
                <LastUpdate u={u} />
                {!u.supported ? (
                  <p className="text-sm text-muted-foreground">This is a development build, so it can't be updated from here.</p>
                ) : u.available && u.latest ? (
                  <div>
                    <Button onClick={() => setConfirm(true)}>
                      <ArrowUpCircle /> Update to {formatVersion(u.latest.version)}
                    </Button>
                  </div>
                ) : (
                  <p className="text-sm text-muted-foreground">
                    {u.latest ? "You have the latest version." : "Check for updates to see if there's a newer version. This asks GitHub for the latest release."}
                  </p>
                )}
              </>
            )}
            <FormError message={check.error?.message} />
          </>
        )}
      </CardContent>
      {confirm && u?.latest && <ConfirmDialog from={u.current} to={u.latest.version} onClose={() => setConfirm(false)} />}
    </Card>
  );
}

/** How the last update from this card ended. */
function LastUpdate({ u }: { u: PanelUpdate }) {
  const l = u.last;
  if (l?.status === "failed") {
    return (
      <Notice tone={l.rolled_back ? "warning" : "danger"}>
        <p>
          The update to {formatVersion(l.to)} failed
          {l.rolled_back && `, and ${formatVersion(l.from)} was put back with its database`}.
        </p>
        <p className="mt-1 break-words text-xs text-muted-foreground">{l.error}</p>
      </Notice>
    );
  }
  // Once updated some other way, "updated to" would be about an older version.
  if (l?.status === "succeeded" && l.to === u.current) {
    return (
      <p className="inline-flex items-center gap-1 text-sm text-success" role="status">
        <Check className="size-4" /> Updated from {formatVersion(l.from)} to {formatVersion(l.to)}
        {l.finished_at && ` on ${new Date(l.finished_at).toLocaleString()}`}
      </p>
    );
  }
  return null;
}

function ConfirmDialog({ from, to, onClose }: { from: string; to: string; onClose: () => void }) {
  const start = useStartPanelUpdate();
  return (
    <Dialog open onClose={onClose} title={`Update Layte Panel to ${formatVersion(to)}?`} locked={start.isPending}>
      <div className="flex flex-col gap-4">
        <ul className="flex list-disc flex-col gap-1 pl-5 text-sm text-muted-foreground">
          <li>The panel is away for a few seconds while it restarts. Your sites keep running.</li>
          <li>The download is checked before anything changes.</li>
          <li>If the new version doesn't start properly, {formatVersion(from)} and the panel's database are put back.</li>
        </ul>
        <FormError message={start.error?.message} />
        <div className="flex justify-end gap-2">
          <Button variant="outline" disabled={start.isPending} onClick={onClose}>
            Cancel
          </Button>
          <Button disabled={start.isPending} onClick={() => start.mutate(to, { onSuccess: onClose })}>
            {start.isPending ? "Starting…" : "Update now"}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
