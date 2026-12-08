import { lookup } from 'dns/promises';
import { isIP } from 'net';
import { config } from '@/core';

export interface UrlPolicy {
  allowPrivate: boolean;
  allowedHosts: string[];
}

/**
 * Validates an outbound URL from a flow: http(s) only, and the host must not
 * resolve to a private, loopback, link-local or otherwise internal address
 * unless the policy allows it. Returns the parsed URL.
 */
export async function assertPublicUrl(raw: string, policy: UrlPolicy = config.ivr.http): Promise<URL> {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    throw new Error('invalid URL');
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    throw new Error(`protocol ${url.protocol} not allowed`);
  }

  const host = url.hostname.toLowerCase().replace(/^\[|\]$/g, '');
  if (policy.allowPrivate || policy.allowedHosts.includes(host)) return url;

  const addresses = isIP(host) ? [host] : (await lookup(host, { all: true })).map((a) => a.address);
  if (addresses.length === 0 || addresses.some(isPrivateAddress)) {
    throw new Error(`host ${host} resolves to a private address`);
  }
  return url;
}

export function isPrivateAddress(ip: string): boolean {
  if (isIP(ip) === 4) {
    const [a, b] = ip.split('.').map(Number);
    return a === 0 || a === 10 || a === 127 || a >= 224
      || (a === 100 && b >= 64 && b <= 127)
      || (a === 169 && b === 254)
      || (a === 172 && b >= 16 && b <= 31)
      || (a === 192 && b === 168);
  }

  const v6 = ip.toLowerCase();
  if (v6 === '::' || v6 === '::1') return true;
  if (v6.startsWith('::ffff:')) return isPrivateAddress(mappedIPv4(v6.slice(7)));
  return /^f[cd]/.test(v6) || /^fe[89ab]/.test(v6);
}

/** `::ffff:7f00:1` and `::ffff:127.0.0.1` both map to 127.0.0.1. */
function mappedIPv4(tail: string): string {
  if (tail.includes('.')) return tail;
  const [hi = 0, lo = 0] = tail.split(':').map((h) => parseInt(h, 16));
  return [hi >> 8, hi & 255, lo >> 8, lo & 255].join('.');
}
