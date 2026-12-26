import { useMutation, useQuery } from "@tanstack/react-query";
import { api } from "./client";

export interface NewLaravelAdmin {
  /** The project lets this user into the panel. */
  allowed: boolean;
  /** Where to sign in ("" if the project didn't say). */
  url: string;
  model_file: string;
  secrets: Record<string, string>;
}

/** GET /sites/{id}/laravel-admin: whether the project has Filament. */
export function useLaravelAdmin(siteId: number, enabled: boolean) {
  return useQuery({
    queryKey: ["sites", siteId, "laravel-admin"],
    queryFn: () => api<{ filament: boolean }>("GET", `/sites/${siteId}/laravel-admin`),
    enabled,
  });
}

/** POST /sites/{id}/laravel-admin: a user for the Filament panel; the password is in this answer only. */
export function useCreateLaravelAdmin(siteId: number) {
  return useMutation({
    mutationFn: (v: { name: string; email: string }) => api<NewLaravelAdmin>("POST", `/sites/${siteId}/laravel-admin`, v),
    gcTime: 0, // don't keep the password around
  });
}
