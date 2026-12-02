import { describe, expect, test } from 'bun:test';
import { EventEmitter } from 'events';
import { AnchorUnavailableError, connectAnchored } from '@/sip/media/anchored-call';

class FakeDialog extends EventEmitter {
  destroyed = false;
  constructor(public remote = { sdp: 'bob-answer' }) { super(); }
  destroy() {
    this.destroyed = true;
    return Promise.resolve();
  }
}

class FakeEndpoint {
  destroyed = false;
  modified?: string;
  bridgedWith?: FakeEndpoint;
  constructor(public local = { sdp: 'fs-webrtc-offer' }) {}
  async modify(sdp: string) { this.modified = sdp; }
  async bridge(other: FakeEndpoint) { this.bridgedWith = other; }
  destroy() {
    this.destroyed = true;
    return Promise.resolve();
  }
}

function harness(opts: { calleeResult?: 'answer' | { status: number } | 'hang'; createFails?: boolean } = {}) {
  const log: string[] = [];
  const callee = new FakeEndpoint();
  const caller = new FakeEndpoint();
  const uac = new FakeDialog();
  const uas = new FakeDialog();
  let cancelled = false;

  const ms = {
    createEndpoint: async (o: any) => {
      log.push(`createEndpoint:${o.headers['X-Enjoys-Media']}`);
      if (opts.createFails) throw new Error('fs down');
      return callee;
    },
    connectCaller: async () => {
      log.push('connectCaller');
      return { endpoint: caller, dialog: uas };
    },
  };
  const srf = {
    createUAC: (uri: string, o: any, progress: any) => {
      log.push(`invite:${uri}:${o.localSdp}:${o.headers.from}`);
      return new Promise((resolve, reject) => {
        const sent = { cancel: () => { cancelled = true; reject({ status: 487 }); } };
        progress.cbRequest(null, sent);
        const result = opts.calleeResult ?? 'answer';
        if (result === 'answer') resolve(uac);
        else if (result !== 'hang') reject(result);
      });
    },
  };
  const req = new EventEmitter();
  const res = { finalResponseSent: false, send: (code: number) => log.push(`send:${code}`) };
  const run = (timeoutMs = 1000) =>
    connectAnchored(srf as any, ms as any, req as any, res as any, 'sip:1002@ws.invalid', {
      from: '"Alice" <sip:1001@example.com>', to: '<sip:1002@example.com>', timeoutMs,
    });
  return { log, callee, caller, uac, uas, req, run, wasCancelled: () => cancelled };
}

describe('connectAnchored', () => {
  test('offers FreeSWITCH WebRTC SDP, answers the caller only after the callee, then bridges', async () => {
    const h = harness();
    const call = await h.run();
    expect(h.log).toEqual([
      'createEndpoint:webrtc',
      'invite:sip:1002@ws.invalid:fs-webrtc-offer:"Alice" <sip:1001@example.com>',
      'connectCaller',
    ]);
    expect(h.callee.modified).toBe('bob-answer');
    expect(h.caller.bridgedWith).toBe(h.callee);
    expect(call.uas).toBe(h.uas as any);
  });

  test('a callee failure keeps its SIP status and never answers the caller', async () => {
    const h = harness({ calleeResult: { status: 486 } });
    await expect(h.run()).rejects.toMatchObject({ status: 486 });
    expect(h.log).not.toContain('connectCaller');
    expect(h.callee.destroyed).toBe(true);
  });

  test('ring timeout cancels the callee and reports 408', async () => {
    const h = harness({ calleeResult: 'hang' });
    await expect(h.run(20)).rejects.toMatchObject({ status: 408 });
    expect(h.wasCancelled()).toBe(true);
    expect(h.callee.destroyed).toBe(true);
  });

  test('caller CANCEL cancels the callee (487)', async () => {
    const h = harness({ calleeResult: 'hang' });
    const pending = h.run();
    await new Promise((r) => setTimeout(r, 5));
    h.req.emit('cancel');
    await expect(pending).rejects.toMatchObject({ status: 487 });
    expect(h.wasCancelled()).toBe(true);
  });

  test('an unavailable media server is reported as AnchorUnavailableError (direct-call fallback)', async () => {
    const h = harness({ createFails: true });
    await expect(h.run()).rejects.toBeInstanceOf(AnchorUnavailableError);
  });

  test('either side hanging up ends the other leg and frees both endpoints', async () => {
    const h = harness();
    await h.run();
    h.uac.emit('destroy');
    expect(h.uas.destroyed).toBe(true);
    expect(h.caller.destroyed).toBe(true);
    expect(h.callee.destroyed).toBe(true);
  });
});
