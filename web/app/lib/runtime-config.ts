/**
 * Runtime configuration (NOT build-time).
 *
 * Values are injected at container start into `/runtime-config.js`, which sets
 * `window.__RUNTIME_CONFIG__`. This lets a single Docker image be deployed to
 * any environment without rebuilding — just change env vars and restart.
 *
 * Local dev: the file is empty/absent, so we fall back to localhost defaults.
 */
export interface RuntimeConfig {
  GO_API_BASE?: string;
  SIGNAL_URL?: string;
  ICE_SERVERS?: RTCIceServer[] | string;
  BRIDGE_URL?: string;
}

declare global {
  interface Window {
    __RUNTIME_CONFIG__?: RuntimeConfig;
  }
}

function runtimeConfig(): RuntimeConfig {
  if (typeof window !== "undefined" && window.__RUNTIME_CONFIG__) {
    return window.__RUNTIME_CONFIG__;
  }
  return {};
}

/** Base URL for the Go API. Falls back to dev (host:3003) when unset. */
export function getGoApiBase(): string {
  const base = runtimeConfig().GO_API_BASE;
  if (base) return base;
  if (typeof window !== "undefined") {
    return `${window.location.protocol}//${window.location.hostname}:3003`;
  }
  return "";
}

/**
 * Signaling WebSocket URL (presence, call events, conferences, queues),
 * separate from the SIP media WS. Served by the Go API at /api/g/signal.
 */
export function getSignalingUrl(): string {
  const base = runtimeConfig().SIGNAL_URL;
  if (base) return withSignalPath(base);
  if (typeof window !== "undefined") {
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    return `${proto}//${window.location.hostname}:3003/api/g/signal`;
  }
  return "";
}

/**
 * The signaling server only accepts WebSocket upgrades on the `/signal` path
 * (see src/websocket/signaling.server.ts → `path: '/signal'`). A configured
 * SIGNAL_URL / PUBLIC_WS_URL that omits it (e.g. "ws://localhost:3002") would
 * connect to "/" and get rejected by the handshake, so default the path to
 * `/signal` whenever none was supplied. An explicit non-root path is trusted
 * as-is (e.g. a custom Caddy mount).
 */
function withSignalPath(url: string): string {
  try {
    const u = new URL(url);
    if (u.pathname === "" || u.pathname === "/") u.pathname = "/signal";
    return u.toString();
  } catch {
    // Not a parseable absolute URL — best-effort: append /signal unless present.
    return /\/signal\/?$/.test(url) ? url : `${url.replace(/\/+$/, "")}/signal`;
  }
}

/**
 * WebRTC ICE servers. Empty locally (instant ICE gathering, no dial delay);
 * in production set STUN + your TURN server via the `PUBLIC_ICE_SERVERS` env.
 */
export function getIceServers(): RTCIceServer[] {
  const v = runtimeConfig().ICE_SERVERS;
  if (!v) return [];
  if (Array.isArray(v)) return v;
  try {
    const parsed = JSON.parse(v);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    console.warn("Invalid ICE_SERVERS runtime config, using none");
    return [];
  }
}

/**
 * Browser-bridge media WebSocket URL (PSTN caller audio <-> this browser),
 * served by the Go engine and separate from the signaling and SIP sockets. The
 * page pairs with `?id=<its own extension>`; the engine signs it in with the
 * login cookie.
 *
 * Prod: set BRIDGE_URL to `wss://DOMAIN/bridge` (Caddy upgrades + proxies it to
 * the bridge, default :3005). Dev: falls back to ws(s)://host:3005.
 */
export function getBridgeUrl(id: string): string {
  let base = runtimeConfig().BRIDGE_URL;
  if (!base) {
    if (typeof window === "undefined") return "";
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    base = `${proto}//${window.location.hostname}:3005`;
  }
  base = base.replace(/\/+$/, "");
  return `${base}/?${new URLSearchParams({ id }).toString()}`;
}
