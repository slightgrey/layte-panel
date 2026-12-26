import type { ReactNode } from "react";
import type { Site } from "@/api/types";
import { Card, CardContent, CardHeader, CardTitle } from "./ui/card";

const code = "font-mono text-xs break-all";

export type Preset = "shopify-app" | "hydrogen";

/** The variables each preset's project reads (names from Shopify's docs). */
export const presetVariables: Record<Preset, string[]> = {
  "shopify-app": ["SHOPIFY_API_KEY", "SHOPIFY_API_SECRET", "SHOPIFY_APP_URL", "SCOPES"],
  hydrogen: ["PUBLIC_STORE_DOMAIN", "PUBLIC_STOREFRONT_API_TOKEN", "PRIVATE_STOREFRONT_API_TOKEN", "SESSION_SECRET"],
};

/** What to do after creating a Shopify app or storefront site. */
export function ShopifyGuide({ site }: { site: Site }) {
  const url = `https://${site.domain}`;
  const steps: ReactNode[] =
    site.app.preset === "shopify-app"
      ? [
          <>
            Get the values with <code className={code}>shopify app env show</code> on your computer, and add them under Environment variables below.{" "}
            <code className={code}>SHOPIFY_APP_URL</code> is <code className={code}>{url}</code>.
          </>,
          <>
            Deploy your app from Git, or upload it. Its <code className={code}>setup</code> script prepares the database before each new version starts.
          </>,
          <>
            Shopify's template keeps its sessions in an SQLite file inside the project, which every deploy replaces. Point Prisma to a MySQL database, or to a file in{" "}
            <code className={code}>{site.root_path.replace(/public$/, "data")}</code>.
          </>,
          <>
            Set <code className={code}>{url}</code> as the app's address in <code className={code}>shopify.app.toml</code>, and run{" "}
            <code className={code}>shopify app deploy</code>.
          </>,
        ]
      : [
          <>
            In your Shopify admin, open the Headless or Hydrogen sales channel and copy the store's domain and the Storefront API tokens. Add them under Environment variables below.
            Some frameworks want a prefix, like <code className={code}>NEXT_PUBLIC_STORE_DOMAIN</code>; your project's <code className={code}>.env.example</code> has the exact names.
          </>,
          <>
            <code className={code}>SESSION_SECRET</code> is any random text of 32 characters or more.
          </>,
          <>Deploy the storefront from Git, or upload it.</>,
          <>
            A project made for Shopify's Oxygen hosting doesn't start on Node.js as it is: it needs a Node.js server entry first. Hydrogen projects on Next.js or Nuxt work without changes.
          </>,
        ];
  return (
    <Card>
      <CardHeader>
        <CardTitle>{site.app.preset === "shopify-app" ? "Set up your Shopify app" : "Set up your Hydrogen storefront"}</CardTitle>
      </CardHeader>
      <CardContent>
        <ol className="flex list-decimal flex-col gap-2 pl-5 text-sm text-muted-foreground">
          {steps.map((s, i) => (
            <li key={i}>{s}</li>
          ))}
        </ol>
      </CardContent>
    </Card>
  );
}
