import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import type { PanelUpdate } from "./types";

export const panelUpdateKey = ["settings", "panel-update"] as const;

/**
 * GET /settings/panel-update. While an update runs it asks every 2 seconds.
 * The panel restarts in between, so failed requests are expected then: the
 * last answer stays in `data` and the polling goes on.
 */
export function usePanelUpdate() {
  return useQuery({
    queryKey: panelUpdateKey,
    queryFn: () => api<PanelUpdate>("GET", "/settings/panel-update"),
    refetchInterval: (q) => (q.state.data?.last?.status === "running" ? 2000 : false),
    refetchIntervalInBackground: true, // an update is often left running in another tab
  });
}

/** POST /settings/panel-update/check: ask GitHub for the latest release. */
export function useCheckPanelUpdate() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api<PanelUpdate>("POST", "/settings/panel-update/check"),
    onSuccess: (r) => qc.setQueryData(panelUpdateKey, r),
  });
}

/** POST /settings/panel-update: update to the version shown. */
export function useStartPanelUpdate() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (version: string) => api<PanelUpdate>("POST", "/settings/panel-update", { version }),
    onSuccess: (r) => qc.setQueryData(panelUpdateKey, r),
  });
}
