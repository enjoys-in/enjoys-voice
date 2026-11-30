import { config } from '@/core';
import type { CallContext, RouteHandler, RouteServices } from './types';
import type { AdmitResult, DialResult } from '@/services';
import { RouteType, conferenceRoomName } from '@/services';
import { SipStatus } from '@/core/types';

const REFUSALS: Record<Exclude<AdmitResult, 'ok'>, [number, string]> = {
  not_found: [SipStatus.NotFound, 'No Such Conference'],
  not_invited: [SipStatus.Forbidden, 'Not Invited'],
  locked: [SipStatus.Forbidden, 'Conference Locked'],
  full: [SipStatus.BusyHere, 'Conference Full'],
};

/**
 * Joins a caller into a multi-party conference room.
 *
 * The browser dials `conf-<roomId>`, which the dial plan classifies as
 * `RouteType.Conference` with `route.target` = the room id. Rooms are created by
 * the signaling server when the host starts a conference; only the host and
 * invited members get in (phone callers use the IVR with the room id + PIN).
 *
 * Media mixing is done by FreeSWITCH `mod_conference`; this handler only anchors
 * the leg on the media server, joins it to the room, and keeps the shared roster
 * in step via ConferenceService.
 */
export class ConferenceHandler implements RouteHandler {
  async handle(ctx: CallContext, services: RouteServices, route?: DialResult): Promise<boolean> {
    if (!route || route.type !== RouteType.Conference) return false;

    // Media server is required to anchor/mix the leg.
    if (!services.ivr) {
      console.warn('🚫 Conference: media server unavailable');
      ctx.res.send(SipStatus.ServiceUnavailable);
      return true;
    }

    // Toll-fraud gate: only a currently-registered user may join a room. The
    // From must be one of our extensions (mirrors Teams/External handlers).
    const caller = ctx.callingNumber;
    if (!caller || !services.db.isRegistered(caller)) {
      console.warn(`🚫 Conference blocked: unregistered caller "${caller}" → conf ${route.target}`);
      services.audit?.log('call_blocked', caller || 'unknown', {
        reason: 'unregistered_conference', roomId: route.target, callId: ctx.callId,
      }, ctx.req.source_address);
      services.db.updateCall(ctx.callId, { status: 'failed', direction: 'outbound' });
      ctx.res.send(SipStatus.Forbidden);
      return true;
    }

    const roomId = route.target;
    const callerName = ctx.req.get('X-Display-Name') || caller;

    const admission = await services.conference.admit(roomId, caller, config.conference.maxMembers);
    if (admission !== 'ok') {
      const [status, reason] = REFUSALS[admission];
      console.warn(`🚫 Conference ${roomId}: ${caller} refused (${admission})`);
      if (admission === 'not_invited') {
        services.audit?.log('call_blocked', caller, {
          reason: 'conference_not_invited', roomId, callId: ctx.callId,
        }, ctx.req.source_address);
      }
      services.db.updateCall(ctx.callId, { status: 'failed', direction: 'outbound' });
      ctx.res.send(status, reason);
      return true;
    }

    await services.conference.markRinging(roomId, caller);
    services.db.updateCall(ctx.callId, { to: `conf:${roomId}`, direction: 'outbound' });
    console.log(`📞 Conference: ${caller} (${callerName}) joining room ${roomId}`);

    const ok = await services.ivr.joinConference(ctx.req, ctx.res, conferenceRoomName(roomId), {
      onJoined: (memberId) => track(services.conference.markJoined(roomId, caller, callerName, memberId)),
      onLeft: () => track(services.conference.markLeft(roomId, caller)),
    });

    services.db.updateCall(ctx.callId, { status: ok ? 'answered' : 'failed' });
    return true;
  }
}

/** Room updates from media callbacks run in the background; log failures. */
function track(p: Promise<unknown>): void {
  p.catch((err: any) => console.warn(`⚠️  conference state update failed: ${err?.message}`));
}
