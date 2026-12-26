import { AppWindow, Check, Code2, FileCode2, Globe, Hexagon, type LucideIcon, ShoppingBag } from "lucide-react";
import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

export type SiteType = "wordpress" | "php" | "laravel" | "static" | "node" | "shopify";

interface TypeInfo {
  id: SiteType;
  name: string;
  icon: LucideIcon;
  short: string;
  /** The details under the picker. */
  creates: ReactNode[];
  needs: ReactNode[];
  next: ReactNode[];
}

const mono = "font-mono text-xs";

export const siteTypes: TypeInfo[] = [
  {
    id: "wordpress",
    name: "WordPress",
    icon: Globe,
    short: "Blog, business site or shop",
    creates: ["The latest WordPress, installed and ready", "A MySQL database", "PHP with its own settings, for this site only"],
    needs: ["A title, and a username and email for the WordPress admin"],
    next: ["Sign in with the password shown once after creation, or with one click from the panel", "Page cache and object cache are on the Overview tab"],
  },
  {
    id: "php",
    name: "PHP",
    icon: FileCode2,
    short: "Your own PHP code, or an existing project",
    creates: [
      <>
        An empty site served from <code className={mono}>public/</code>
      </>,
      "A MySQL database, if you want one",
    ],
    needs: ["Your code: any PHP app, or an existing WordPress or Laravel project"],
    next: ["Upload it on the Files & SFTP tab", "Import a database dump on the Database tab"],
  },
  {
    id: "laravel",
    name: "Laravel",
    icon: Code2,
    short: "A new Laravel project",
    creates: [
      "The latest Laravel, installed with Composer",
      <>
        A MySQL database, set up in <code className={mono}>.env</code>, with the first migrations run
      </>,
      "Laravel's scheduler, every minute (Cron tab)",
    ],
    needs: ["PHP 8.3 or newer", "A minute or two: Composer downloads about 80 packages"],
    next: [
      <>
        Edit the code and <code className={mono}>.env</code> on the Files & SFTP tab; both are outside the folder visitors can reach
      </>,
      "For a project you already have, deploy it from Git on the App tab",
    ],
  },
  {
    id: "static",
    name: "Static",
    icon: AppWindow,
    short: "A built React, Vue or Angular app, or plain HTML",
    creates: [
      <>
        A site that serves the files in <code className={mono}>public/</code>
      </>,
      "Addresses of a single-page app that work when opened directly",
    ],
    needs: [
      <>
        A Git repository, or the finished build (<code className={mono}>npm run build</code> on your computer)
      </>,
    ],
    next: ["Deploy from Git on the App tab, or upload the build; a .zip can be unpacked in Files", "Nothing runs on the server, so it needs almost no RAM"],
  },
  {
    id: "node",
    name: "Node.js",
    icon: Hexagon,
    short: "Express, Next.js, Nuxt, NestJS…",
    creates: [
      "Its own Node.js, apart from any other on the server",
      "A service that starts with the server and after a crash, with a RAM limit",
      "A small example app, until you upload yours",
    ],
    needs: [
      <>
        An app that listens on the port in <code className={mono}>PORT</code>
      </>,
      "RAM: from about 60 MB for a small app",
    ],
    next: ["Deploy from Git on the App tab, or upload the project", "Set its variables on the App tab"],
  },
  {
    id: "shopify",
    name: "Shopify",
    icon: ShoppingBag,
    short: "A custom Shopify app or a Hydrogen storefront",
    creates: ["A Node.js site for the code of your app or storefront", "A guide on its App tab, with the variables Shopify needs"],
    needs: [
      "The code. A Shopify store itself always runs at Shopify and can't be hosted here",
      "HTTPS: Shopify only opens apps on https:// addresses",
    ],
    next: ["Fill in the variables on the App tab", "Deploy from Git, or upload the project"],
  },
];

function List({ title, items }: { title: string; items: ReactNode[] }) {
  return (
    <div>
      <p className="eyebrow mb-1.5">{title}</p>
      <ul className="flex flex-col gap-1 text-sm text-muted-foreground">
        {items.map((it, i) => (
          <li key={i} className="flex gap-2">
            <Check className="mt-0.5 size-3.5 shrink-0 text-primary" aria-hidden="true" />
            <span className="min-w-0">{it}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

/** What kind of site to create, with what each one gives you and needs. */
export function SiteTypePicker({ value, onChange }: { value: SiteType; onChange: (t: SiteType) => void }) {
  const info = siteTypes.find((t) => t.id === value)!;
  return (
    <div className="flex flex-col gap-4">
      <div role="radiogroup" aria-label="Site type" className="grid grid-cols-2 gap-3 sm:grid-cols-3">
        {siteTypes.map(({ id, name, icon: Icon, short }) => (
          <label
            key={id}
            className={cn(
              "flex cursor-pointer flex-col gap-1 rounded-[14px] p-3.5 transition-all has-focus-visible:ring-2 has-focus-visible:ring-ring",
              id === value ? "bg-background shadow-inset" : "shadow-raised-sm hover:bg-muted/60",
            )}
          >
            <input type="radio" name="site-type" value={id} checked={id === value} onChange={() => onChange(id)} className="sr-only" />
            <span className={cn("flex items-center gap-2 text-sm font-medium", id === value && "text-primary")}>
              <Icon className="size-4" /> {name}
            </span>
            <span className="text-xs text-muted-foreground">{short}</span>
          </label>
        ))}
      </div>
      <div className="grid gap-4 rounded-[14px] p-4 shadow-inset sm:grid-cols-3" aria-live="polite">
        <List title="You get" items={info.creates} />
        <List title="You need" items={info.needs} />
        <List title="Next" items={info.next} />
      </div>
    </div>
  );
}
