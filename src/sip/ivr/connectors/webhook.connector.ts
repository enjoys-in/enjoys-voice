import { createHmac } from 'crypto';
import { config } from '@/core';
import type { ConnectorHandler } from './connector.types';
import { assertPublicUrl } from './url-guard';

/** Settings stored in a `webhook`-type connector's `config` JSONB. */
export interface WebhookConnectorConfig {
  url?: string;
  method?: string;
  headers?: Record<string, string>;
  secret?: string;
}

export interface WebhookRequest {
  body: Record<string, unknown>;
  timeoutMs?: number;
}

export interface WebhookResponse {
  status: number;
  data: unknown;
}

const MAX_RESPONSE_BYTES = 256 * 1024;
const MAX_TIMEOUT_MS = 15_000;
const BODYLESS = new Set(['GET', 'HEAD', 'DELETE']);

/**
 * Calls the connector's endpoint. Body methods send JSON (HMAC-signed as
 * `X-Webhook-Signature: sha256=<hex>` when a secret is set); GET/HEAD/DELETE
 * send the payload's scalar fields as query parameters instead.
 */
export const webhookConnector: ConnectorHandler<WebhookRequest, WebhookResponse> = {
  type: 'webhook',
  async send(cfg: WebhookConnectorConfig, req) {
    const url = await assertPublicUrl(cfg.url ?? '');
    const method = (cfg.method || 'POST').toUpperCase();
    const headers: Record<string, string> = {
      'User-Agent': 'EnjoysVoice-IVR/1',
      Accept: 'application/json',
      ...(cfg.headers ?? {}),
    };

    let raw: string | undefined;
    if (BODYLESS.has(method)) {
      for (const [k, v] of Object.entries(req.body)) {
        if (v !== null && typeof v !== 'object') url.searchParams.set(k, String(v));
      }
    } else {
      raw = JSON.stringify(req.body);
      headers['Content-Type'] = 'application/json';
      if (cfg.secret) headers['X-Webhook-Signature'] = `sha256=${createHmac('sha256', cfg.secret).update(raw).digest('hex')}`;
    }

    const res = await fetch(url, {
      method,
      headers,
      body: raw,
      redirect: 'error',
      signal: AbortSignal.timeout(Math.min(req.timeoutMs || config.ivr.http.timeoutMs, MAX_TIMEOUT_MS)),
    });
    const text = await readLimited(res, MAX_RESPONSE_BYTES);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return { status: res.status, data: parseBody(text) };
  },
};

async function readLimited(res: Response, limit: number): Promise<string> {
  if (!res.body) return '';
  const reader = res.body.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    if (size > limit) {
      await reader.cancel();
      throw new Error(`response exceeds ${limit} bytes`);
    }
    chunks.push(value);
  }
  return Buffer.concat(chunks).toString('utf8');
}

function parseBody(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}
