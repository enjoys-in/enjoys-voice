import type { EventEmitter } from 'events';
import type Srf from 'drachtio-srf';
import type Mrf from 'drachtio-fsmrf';

/** Anchoring couldn't start (media server unavailable); the caller may fall back to a direct call. */
export class AnchorUnavailableError extends Error {}

/** A call whose audio flows Alice ◄─► FreeSWITCH ◄─► Bob. */
export interface AnchoredCall {
  /** Caller-facing dialog. */
  uas: Srf.Dialog;
  /** Callee-facing dialog. */
  uac: Srf.Dialog;
  callerEndpoint: Mrf.Endpoint;
  calleeEndpoint: Mrf.Endpoint;
}

export interface AnchorOptions {
  /** From header sent to the callee, e.g. `"Alice" <sip:1001@domain>`. */
  from: string;
  /** To header sent to the callee. */
  to: string;
  /** Ring time before giving up (reported as 408, like the B2BUA timeout). */
  timeoutMs: number;
}

/** Header the FreeSWITCH mrf dialplan maps to media_webrtc=true (WebRTC offer to a browser). */
const WEBRTC_HEADER = { 'X-Enjoys-Media': 'webrtc' };

/**
 * Connect caller and callee through FreeSWITCH. The caller's INVITE stays
 * unanswered until the callee answers, so on failure the caller can still run
 * its busy / no-answer / offline fallbacks: errors carry the callee's SIP
 * status (408 on ring timeout, 487 when the caller cancelled).
 */
export async function connectAnchored(
  srf: Srf,
  ms: Mrf.MediaServer,
  req: Srf.SrfRequest,
  res: Srf.SrfResponse,
  contactUri: string,
  opts: AnchorOptions,
): Promise<AnchoredCall> {
  let calleeEndpoint: Mrf.Endpoint;
  try {
    calleeEndpoint = await ms.createEndpoint({ headers: WEBRTC_HEADER });
  } catch (err: any) {
    throw new AnchorUnavailableError(`callee endpoint: ${err?.message ?? err}`);
  }
  const offer = calleeEndpoint.local.sdp;
  if (!offer) {
    destroyQuietly(calleeEndpoint);
    throw new AnchorUnavailableError('callee endpoint produced no SDP offer');
  }

  let uac: Srf.Dialog;
  try {
    uac = await inviteCallee(srf, req, contactUri, offer, opts);
    await calleeEndpoint.modify(uac.remote.sdp);
  } catch (err) {
    destroyQuietly(calleeEndpoint);
    throw err;
  }

  try {
    const { endpoint: callerEndpoint, dialog: uas } = await ms.connectCaller(req as any, res as any);
    await callerEndpoint.bridge(calleeEndpoint);
    const call: AnchoredCall = { uas: uas as unknown as Srf.Dialog, uac, callerEndpoint, calleeEndpoint };
    linkTeardown(call);
    return call;
  } catch (err: any) {
    destroyQuietly(uac);
    destroyQuietly(calleeEndpoint);
    if (!res.finalResponseSent) res.send(503);
    // 488: the callee answered but the caller's media couldn't be set up — not a callee outcome.
    throw Object.assign(new Error(`caller media setup failed: ${err?.message ?? err}`), { status: 488 });
  }
}

/** Destroy a dialog or endpoint, ignoring "already gone" (destroy may return void or a promise). */
export function destroyQuietly(target: { destroy(): unknown }): void {
  try {
    const result = target.destroy() as { catch?: (fn: () => void) => unknown } | undefined;
    result?.catch?.(() => {});
  } catch {
    /* already gone */
  }
}

/** INVITE the callee with FreeSWITCH's offer; a caller CANCEL or the ring timeout cancels it. */
async function inviteCallee(
  srf: Srf,
  req: Srf.SrfRequest,
  contactUri: string,
  offer: string,
  opts: AnchorOptions,
): Promise<Srf.Dialog> {
  const caller = req as unknown as EventEmitter;
  let outbound: { cancel?: (cb: () => void) => void } | undefined;
  let timedOut = false;
  const cancel = () => outbound?.cancel?.(() => {});
  const timer = setTimeout(() => {
    timedOut = true;
    cancel();
  }, opts.timeoutMs);
  caller.on('cancel', cancel);

  // drachtio-srf calls cbRequest(err, sentRequest); its bundled typings omit the error argument.
  const cbRequest = ((_err: unknown, sent: typeof outbound) => { outbound = sent; }) as unknown as (r: Srf.SrfRequest) => void;

  try {
    return await srf.createUAC(contactUri, { localSdp: offer, headers: { from: opts.from, to: opts.to } }, { cbRequest });
  } catch (err: any) {
    if (timedOut) throw Object.assign(err ?? new Error('no answer'), { status: 408 });
    throw err;
  } finally {
    clearTimeout(timer);
    caller.removeListener('cancel', cancel);
  }
}

/** Either side hanging up ends the other and frees both media endpoints (once). */
function linkTeardown(call: AnchoredCall): void {
  let done = false;
  const end = (gone: Srf.Dialog) => {
    if (done) return;
    done = true;
    destroyQuietly(gone === call.uas ? call.uac : call.uas);
    destroyQuietly(call.callerEndpoint);
    destroyQuietly(call.calleeEndpoint);
  };
  call.uas.on('destroy', () => end(call.uas));
  call.uac.on('destroy', () => end(call.uac));
}
