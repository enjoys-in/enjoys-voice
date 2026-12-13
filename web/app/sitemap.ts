import type { MetadataRoute } from "next";

import { SITE_URL as siteUrl } from "./lib/site";

// Generates /sitemap.xml. Only the public landing route is listed; the
// authenticated app shell and admin area are intentionally excluded.
export default function sitemap(): MetadataRoute.Sitemap {
  return [
    {
      url: siteUrl,
      lastModified: new Date(),
      changeFrequency: "monthly",
      priority: 1,
    },
  ];
}
