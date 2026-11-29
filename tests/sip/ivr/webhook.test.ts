import { afterAll, beforeAll, describe, expect, test } from 'bun:test';
import { createHmac } from 'crypto';
import { config } from '@/core';
import { FlowContext, runFlow } from '@/sip/ivr/flow-runner';
import { assertPublicUrl, isPrivateAddress } from '@/sip/ivr/connectors/url-guard';
import { webhookConnector } from '@/sip/ivr/connectors/webhook.connector';
import type { Connectors } from '@/sip/ivr/connectors';
import type { IvrFlowGraph } from '@/sip/ivr/flow.types';

describe('url guard', () => {
  const strict = { allowPrivate: false, allowedHosts: [] };

  test('flags internal addresses', () => {
    for (const ip of ['127.0.0.1', '10.1.2.3', '172.20.0.5', '192.168.1.1', '169.254.169.254', '100.64.0.1', '0.0.0.0', '::1', 'fd00::1', 'fe80::1', '::ffff:127.0.0.1', '::ffff:7f00:1']) {
      expect(isPrivateAddress(ip)).toBe(true);
    }
    for (const ip of ['8.8.8.8', '1.1.1.1', '2606:4700::1111']) {
      expect(isPrivateAddress(ip)).toBe(false);
    }
  });

  test('rejects private hosts, bad schemes and localhost names', async () => {
    await expect(assertPublicUrl('http://127.0.0.1/x', strict)).rejects.toThrow('private');
    await expect(assertPublicUrl('http://[::ffff:127.0.0.1]/x', strict)).rejects.toThrow('private');
    await expect(assertPublicUrl('http://localhost/x', strict)).rejects.toThrow('private');
    await expect(assertPublicUrl('file:///etc/passwd', strict)).rejects.toThrow('protocol');
    await expect(assertPublicUrl('not a url', strict)).rejects.toThrow('invalid');
  });

  test('allows public IPs and explicitly allowed hosts', async () => {
    expect((await assertPublicUrl('https://8.8.8.8/hook', strict)).hostname).toBe('8.8.8.8');
    expect((await assertPublicUrl('http://localhost/x', { allowPrivate: false, allowedHosts: ['localhost'] })).hostname).toBe('localhost');
  });
});

describe('webhook connector', () => {
  let server: ReturnType<typeof Bun.serve>;
  let last: { method: string; url: URL; body: string; signature: string | null };
  const original = { ...config.ivr.http };

  beforeAll(() => {
    config.ivr.http.allowPrivate = true;
    server = Bun.serve({
      port: 0,
      async fetch(req) {
        const url = new URL(req.url);
        last = { method: req.method, url, body: await req.text(), signature: req.headers.get('x-webhook-signature') };
        if (url.pathname === '/fail') return new Response('nope', { status: 500 });
        if (url.pathname === '/redirect') return Response.redirect('http://example.com', 302);
        if (url.pathname === '/big') return new Response('x'.repeat(300 * 1024));
        return Response.json({ customer: { name: 'Asha', balance: 42 } });
      },
    });
  });

  afterAll(() => {
    server.stop(true);
    Object.assign(config.ivr.http, original);
  });

  const base = () => `http://localhost:${server.port}`;

  test('POSTs signed JSON and parses the JSON response', async () => {
    const res = await webhookConnector.send(
      { url: `${base()}/lookup`, method: 'POST', secret: 's3cret' },
      { body: { caller_id: '1001' } },
    );
    expect(res).toEqual({ status: 200, data: { customer: { name: 'Asha', balance: 42 } } });
    expect(last.method).toBe('POST');
    expect(JSON.parse(last.body)).toEqual({ caller_id: '1001' });
    expect(last.signature).toBe(`sha256=${createHmac('sha256', 's3cret').update(last.body).digest('hex')}`);
  });

  test('GET sends scalar fields as query parameters', async () => {
    await webhookConnector.send({ url: `${base()}/lookup?x=1`, method: 'GET' }, { body: { caller_id: '1001', nested: { a: 1 } } });
    expect(last.method).toBe('GET');
    expect(last.url.searchParams.get('caller_id')).toBe('1001');
    expect(last.url.searchParams.get('x')).toBe('1');
    expect(last.url.searchParams.has('nested')).toBe(false);
  });

  test('fails on non-2xx, redirects and oversized responses', async () => {
    await expect(webhookConnector.send({ url: `${base()}/fail` }, { body: {} })).rejects.toThrow('HTTP 500');
    await expect(webhookConnector.send({ url: `${base()}/redirect` }, { body: {} })).rejects.toThrow();
    await expect(webhookConnector.send({ url: `${base()}/big` }, { body: {} })).rejects.toThrow('exceeds');
  });

  test('blocks private targets when the policy does not allow them', async () => {
    config.ivr.http.allowPrivate = false;
    try {
      await expect(webhookConnector.send({ url: `${base()}/lookup` }, { body: {} })).rejects.toThrow('private');
    } finally {
      config.ivr.http.allowPrivate = true;
    }
  });
});

describe('webhook node', () => {
  const media = {
    play: async () => {},
    collect: async () => '',
    collectDigits: async () => '',
    voicemail: async () => {},
    transfer: async () => true,
    isHungUp: () => false,
  };

  function graph(body?: string): IvrFlowGraph {
    return {
      id: 'f', name: 'crm', extension: '5000', enabled: true,
      nodes: [
        { id: 's', data: { kind: 'start' } },
        {
          id: 'w',
          data: {
            kind: 'webhook', connectorId: '4', body,
            assign: [
              { variable: 'customer_name', path: 'customer.name' },
              { variable: 'caller_id', path: 'customer.name' },
            ],
          },
        },
        { id: 'ok', data: { kind: 'email', connectorId: '1', body: '${customer_name}|${caller_id}|${http_status}' } },
        { id: 'ko', data: { kind: 'voicemail' } },
      ],
      edges: [
        { source: 's', target: 'w' },
        { source: 'w', target: 'ok', sourceHandle: 'success' },
        { source: 'w', target: 'ko', sourceHandle: 'failure' },
      ],
    };
  }

  async function run(g: IvrFlowGraph, ok: boolean) {
    const sent: unknown[] = [];
    const emails: string[] = [];
    const connectors: Connectors = {
      run: async (_id, type, payload) => {
        if (type === 'email') {
          emails.push((payload as { body: string }).body);
          return { ok: true };
        }
        sent.push(payload);
        return ok
          ? { ok: true, data: { status: 200, data: { customer: { name: 'Asha "A"' } } } as any }
          : { ok: false };
      },
    };
    const result = await runFlow(
      g,
      { callId: 'c', callerNumber: '1001', dialedNumber: '5000' },
      media,
      { connectors },
    );
    return { result, sent, emails };
  }

  test('success maps response fields into vars without touching reserved ones', async () => {
    const r = await run(graph('{"who":"${caller_id}","flow":"crm"}'), true);
    expect(r.result).toBe('completed');
    expect(r.sent).toEqual([{ body: { who: '1001', flow: 'crm' }, timeoutMs: undefined }]);
    expect(r.emails).toEqual(['Asha "A"|1001|200']);
  });

  test('JSON templates escape variable values', () => {
    const ctx = new FlowContext(graph(), { callId: 'c', callerNumber: '1001', dialedNumber: '5000' }, media, {
      connectors: { run: async () => ({ ok: false }) },
    });
    ctx.setVar('note', 'say "hi"\n\\');
    expect(JSON.parse(ctx.renderJson('{"note":"${note}"}'))).toEqual({ note: 'say "hi"\n\\' });
    expect(ctx.setVar('caller_id', 'x')).toBe(false);
    expect(ctx.setVar('bad-name', 'x')).toBe(false);
  });

  test('blank body sends call facts', async () => {
    const r = await run(graph(), true);
    expect((r.sent[0] as any).body).toMatchObject({ event: 'ivr.webhook', call_id: 'c', caller_id: '1001', flow: 'crm' });
  });

  test('connector failure or invalid JSON takes the failure branch', async () => {
    expect((await run(graph(), false)).result).toBe('voicemail');
    expect((await run(graph('{not json'), true)).result).toBe('voicemail');
  });
});
