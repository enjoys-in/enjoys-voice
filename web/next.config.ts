import type { NextConfig } from "next";
import { readFileSync } from "node:fs";
import { join } from "node:path";

// Surface the app version (web/package.json) to the client so the UI can show
// it. Inlined at build time as a NEXT_PUBLIC_* env var. Bumped by the
// pre-commit hook (.githooks/pre-commit → scripts/bump-version.mjs).
const { version } = JSON.parse(
  readFileSync(join(process.cwd(), "package.json"), "utf8")
) as { version: string };

const nextConfig: NextConfig = {
  // Emit a self-contained server (.next/standalone) so the runtime image only
  // needs that + .next/static + public — not the full node_modules/source.
  output: "standalone",
  env: {
    NEXT_PUBLIC_APP_VERSION: version,
  },
  // The admin area moved to /control-plane; keep old links working.
  async redirects() {
    return [
      { source: "/admin", destination: "/control-plane", permanent: true },
      { source: "/admin/:path*", destination: "/control-plane/:path*", permanent: true },
    ];
  },
  eslint: {
    // Lint is enforced separately (`bun run lint` / CI). A fresh `bun install`
    // inside the Docker image can resolve ESLint plugin versions that promote
    // some warnings to errors, breaking the production build. Don't gate the
    // image build on lint — only on type/compile errors.
    ignoreDuringBuilds: true,
  },
};

export default nextConfig;
