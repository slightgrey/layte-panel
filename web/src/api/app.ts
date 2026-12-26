import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import { siteKey } from "./sites";
import type { AppSettings, AppSource, AppStatus, JobStarted, NodeVersion, Site } from "./types";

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

/** PUT /sites/{id}/app/source: where Deploy takes the site from. */
export function useSetAppSource(id: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (v: AppSource) => api<Site>("PUT", `/sites/${id}/app/source`, v),
    onSuccess: (site) => qc.setQueryData(siteKey(id), site),
  });
}

/** POST /sites/{id}/app/deploy-key: the public key; made if there is none. */
export function useDeployKey(id: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api<{ public_key: string }>("POST", `/sites/${id}/app/deploy-key`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["sites", id, "app"] }),
  });
}

/** POST /sites/{id}/app/deploy: fetch, build, put live (job). */
export function useDeploy(id: number) {
  return useMutation({ mutationFn: () => api<JobStarted>("POST", `/sites/${id}/app/deploy`) });
}

/** POST /sites/{id}/app/rollback: the previous version again (job). */
export function useRollBack(id: number) {
  return useMutation({ mutationFn: () => api<JobStarted>("POST", `/sites/${id}/app/rollback`) });
}
