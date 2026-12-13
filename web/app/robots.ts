import type { MetadataRoute } from "next";

import { SITE_URL as siteUrl } from "./lib/site";

// Generates /robots.txt. The app is a private VoIP dashboard, so only the
// public landing route is crawlable; the authenticated app shell and admin
// area are disallowed. Points crawlers at the sitemap for discovery.
export default function robots(): MetadataRoute.Robots {
  return {
    rules: [
      {
        userAgent: "*",
        allow: "/",
        disallow: ["/control-plane", "/api/"],
      },
    ],
    sitemap: `${siteUrl}/sitemap.xml`,
    host: siteUrl,
  };
}
