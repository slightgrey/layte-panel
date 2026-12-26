import { Undo2, UserRound } from "lucide-react";
import { useMe, useSwitchBack } from "@/api/auth";
import { useSite } from "@/api/sites";
import { Button } from "@/components/ui/button";

/** An admin viewing the panel as a site login: whose view this is, and the way back. */
export function ViewingAsBar() {
  const me = useMe().data;
  const viewing = Boolean(me?.acting_admin);
  const site = useSite(me?.user.site_id ?? 0, viewing);
  const back = useSwitchBack();
  if (!me || !viewing) return null;
  return (
    <div
      role="status"
      className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 rounded-[1.25rem] bg-warning px-4 py-2 text-sm text-background shadow-raised md:px-5"
    >
      <p className="flex min-w-0 items-center gap-2">
        <UserRound className="size-4 shrink-0" />
        <span className="min-w-0 break-words">
          Viewing as <strong>{me.user.username}</strong>
          {site.data && ` (${site.data.domain})`}
          {back.error && ` · ${back.error.message}`}
        </span>
      </p>
      <Button size="sm" variant="outline" className="text-foreground" disabled={back.isPending || back.isSuccess} onClick={() => back.mutate()}>
        <Undo2 /> Switch back
      </Button>
    </div>
  );
}
