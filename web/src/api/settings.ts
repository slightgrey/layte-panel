import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./client";
import type { AlertSettings, AlertSettingsInput } from "./types";

export const alertSettingsKey = ["settings", "alerts"] as const;

/** GET /settings/alerts: email alert settings (no secrets). */
export function useAlertSettings() {
  return useQuery({ queryKey: alertSettingsKey, queryFn: () => api<AlertSettings>("GET", "/settings/alerts") });
}

/** PUT /settings/alerts: save the form. */
export function useSaveAlertSettings() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (v: AlertSettingsInput) => api<AlertSettings>("PUT", "/settings/alerts", v),
    onSuccess: (r) => qc.setQueryData(alertSettingsKey, r),
  });
}

/** POST /settings/alerts/test: send a test email with the form as it is (nothing is saved). */
export function useTestAlertEmail() {
  return useMutation({
    mutationFn: (v: AlertSettingsInput) => api<{ sent: boolean; to: string[] }>("POST", "/settings/alerts/test", v),
  });
}
