import { CircleCheck, CircleX } from "lucide-react";
import type { AppStatus, SystemInfo } from "@/api/types";
import { cn } from "@/lib/utils";
import { Meter } from "./UsageCard";
import { Notice } from "./ui/notice";

/**
 * RAM for installing the packages and building, in MB. The first three are
 * measured with each tool's starter project (December 2026: it worked from
 * 320, 400 and 500 MB), plus some margin; the last one is an estimate.
 */
const needs = [
  { what: "Small React or Vue app (Vite)", mb: 400 },
  { what: "Small Next.js or Nuxt app", mb: 500 },
  { what: "Small Angular app", mb: 600 },
  { what: "Bigger projects", mb: 1000 },
];
const smallest = needs[0]!.mb;

/** A Laravel site's deploys, measured the same way with a new Laravel project. */
const laravelNeeds = [
  { what: "PHP packages (Composer)", mb: 150 },
  { what: "The same, and a small project's assets (Vite)", mb: 350 },
  { what: "Bigger projects", mb: 1000 },
];
const laravelAssets = laravelNeeds[1]!.mb;

/** RAM in MB; total and free are only known to admins. */
export interface BuildRam {
  /** What a build may use now. */
  build: number;
  total?: number;
  free?: number;
  /** The site login's RAM limit, if it has one. */
  plan?: number;
  laravel?: boolean;
}

/** The RAM check of a site's App tab. */
export function buildRam(s?: AppStatus, laravel = false): BuildRam | undefined {
  return s && { laravel, build: s.build_memory_mb, total: s.total_memory_mb, free: s.free_memory_mb, plan: s.plan_memory_mb };
}

/** The same before there is a site; the server keeps 128 MB out of a build's reach. */
export function serverBuildRam(s: SystemInfo): BuildRam {
  const free = Math.floor(s.memory.available / 2 ** 20);
  return { build: Math.max(0, free - 128), total: Math.floor(s.memory.total / 2 ** 20), free };
}

/** Asks before a build that will most likely run out of RAM; true = go on. */
export function confirmBuild(ram?: BuildRam) {
  if (!ram || ram.build >= (ram.laravel ? laravelAssets : smallest)) return true;
  if (ram.laravel) {
    return confirm(
      `A deploy can use about ${ram.build} MB of RAM now. If the project has assets to build (npm run build), even a small one needs about ${laravelAssets} MB: it will probably be stopped halfway, and slows down the other sites until then. The site stays as it is in that case. With the built assets in the repository, npm isn't needed.\n\nDeploy anyway?`,
    );
  }
  return confirm(
    `A build can use about ${ram.build} MB of RAM now, and even a small one needs about ${smallest} MB. It will probably be stopped halfway, and slows down the other sites until then. Building on your computer and uploading the result is safer.\n\nBuild here anyway?`,
  );
}

/** The RAM a build can get now, against what builds usually take. */
export function BuildRamCheck({ ram }: { ram: BuildRam }) {
  const { build, total, free, plan, laravel } = ram;
  return (
    <div className="flex flex-col gap-3 rounded-[14px] p-4 text-sm shadow-inset" role="group" aria-label="RAM for a build">
      {total && free !== undefined ? (
        <Meter label="Server RAM now" used={total - free} limit={total} text={`${free} MB free of ${total} MB`} />
      ) : null}
      <p>
        A build can use about <span className="font-medium tabular-nums">{build} MB</span> now.{" "}
        <span className="text-muted-foreground">
          {plan ? `The login's limit is ${plan} MB, shared with its sites.` : "The rest stays for the server and its sites."}
        </span>
      </p>
      <ul className="flex flex-col gap-1.5">
        {(laravel ? laravelNeeds : needs).map(({ what, mb }) => {
          const fits = build >= mb;
          const Icon = fits ? CircleCheck : CircleX;
          return (
            <li key={what} className="flex items-start gap-2">
              <Icon className={cn("mt-0.5 size-4 shrink-0", fits ? "text-success" : "text-destructive")} aria-hidden="true" />
              <div className="flex min-w-0 flex-1 flex-col sm:flex-row sm:justify-between sm:gap-3">
                <span>{what}</span>
                <span className="text-muted-foreground tabular-nums">
                  about {mb} MB: <span className={cn("font-medium", fits ? "text-foreground" : "text-destructive")}>{fits ? "should fit" : "too little RAM"}</span>
                </span>
              </div>
            </li>
          );
        })}
      </ul>
      {laravel && build < laravelAssets ? (
        <Notice tone="warning">
          There is too little RAM now to build assets here. Build them on your computer and add <code className="font-mono text-xs">public/build</code> to the
          repository (take it out of <code className="font-mono text-xs">.gitignore</code>): Layte then leaves npm out. A project without assets isn't affected.
        </Notice>
      ) : !laravel && build < smallest ? (
        <Notice tone="danger">
          Don't build here now: there is too little RAM. Build on your computer and upload the result instead. If a build runs out of RAM, the site stays as it is.
        </Notice>
      ) : (
        <p className="text-xs text-muted-foreground">These are rough numbers; your project may need more. If a build runs out of RAM, the site stays as it is.</p>
      )}
    </div>
  );
}
