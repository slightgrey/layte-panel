import { useMutation, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import type { AppSettings, AppStatus, JobStarted, NodeVersion } from "./types";

/** GET /node/versions: the Node.js versions a site can use, newest first. */
export function useNodeVersions(enabled = true) {
  return useQuery({
    queryKey: ["node", "versions"],
    queryFn: () => api<{ versions: NodeVersion[] }>("GET", "/node/versions"),
    staleTime: 5 * 60_000,
    enabled,
  });
}

/** The version offered first: the middle line, supported for long and by most packages. */
export const defaultNode = "24";

/** GET /sites/{id}/app: how the app is doing (kept fresh while the tab is open). */
export function useAppStatus(id: number, enabled = true) {
  return useQuery({
    queryKey: ["sites", id, "app"],
    queryFn: () => api<AppStatus>("GET", `/sites/${id}/app`),
    refetchInterval: 10_000,
    enabled,
  });
}

/** PUT /sites/{id}/app: change the settings (job; restarts a running app). */
export function useSetApp(id: number) {
  return useMutation({ mutationFn: (v: Partial<AppSettings>) => api<JobStarted>("PUT", `/sites/${id}/app`, v) });
}

export type AppOp = "start" | "stop" | "restart" | "update";

/** POST /sites/{id}/app/{op} (job). */
export function useControlApp(id: number) {
  return useMutation({ mutationFn: (op: AppOp) => api<JobStarted>("POST", `/sites/${id}/app/${op}`) });
}

/** PUT /sites/{id}/app/variables: values are write-only (job; restarts a running app). */
export function useSetAppVariables(id: number) {
  return useMutation({
    mutationFn: (v: { set?: Record<string, string>; remove?: string[] }) => api<JobStarted>("PUT", `/sites/${id}/app/variables`, v),
    gcTime: 0, // don't keep the values around
  });
}

/** POST /sites/{id}/app/install: install the packages, build if asked, restart (job). */
export function useInstallApp(id: number) {
  return useMutation({ mutationFn: (build: boolean) => api<JobStarted>("POST", `/sites/${id}/app/install`, { build }) });
}
