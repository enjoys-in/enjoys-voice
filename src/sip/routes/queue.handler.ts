import { config } from '@/core';
import type { CallContext, RouteHandler, RouteServices } from './types';
import type { DialResult } from '@/services';
import { RouteType } from '@/services';
import { SipStatus } from '@/core/types';
import { DecisionType, UnavailableReason, announcementText } from '@/modules/routing';

/**
 * Distributes a caller into a call queue (ACD).
 *
 * The caller dials `queue-<id>`, which the dial plan classifies as
 * `RouteType.Queue` with `route.target` = the queue id. Queues are declared up
 * front in config (id, display name, agent roster, strategy); a dial into an
 * unknown id is rejected with 404.
 *
 * Unlike the conference handler, queues are also a normal inbound destination
 * for PSTN customers, so trunk-originated callers are allowed alongside our own
 * registered users (internal callers must still be registered, mirroring the
 * other handlers' toll-fraud gate). The handler enqueues the caller in
 * QueueService for the live supervisor view, then hands off to
 * IVRSystem.enqueueCaller which anchors the leg, plays hold music, rings the
 * available agents one at a time, and bridges to whoever answers. The Queue
 * service's strategy decides which agent is rung next.
 */
export class QueueHandler implements RouteHandler {
  async handle(ctx: CallContext, services: RouteServices, route?: DialResult): Promise<boolean> {
    if (!route || route.type !== RouteType.Queue) return false;

    // Media server is required to anchor the caller and bridge to an agent.
    if (!services.ivr) {
      console.warn('🚫 Queue: media server unavailable');
      ctx.res.send(SipStatus.ServiceUnavailable);
      return true;
    }

    const queueId = route.target;
    const queue = services.queue.getQueue(queueId);
    if (!queue) {
      console.warn(`🚫 Queue not found: "${queueId}"`);
      ctx.res.send(SipStatus.NotFound, 'Queue Not Found');
      return true;
    }

    // Toll-fraud gate: internal callers must be registered; PSTN callers
    // arriving over the trunk are allowed (queues are a public inbound target).
    const caller = ctx.callingNumber || 'unknown';
    const fromTrunk = services.trunk.isFromTrunk(ctx.req.source_address);
    if (!fromTrunk && !services.db.isRegistered(caller)) {
      console.warn(`🚫 Queue blocked: unregistered caller "${caller}" → queue ${queueId}`);
      services.audit?.log('call_blocked', caller, {
        reason: 'unregistered_queue', queueId, callId: ctx.callId,
      }, ctx.req.source_address);
      services.db.updateCall(ctx.callId, { status: 'failed' });
      ctx.res.send(SipStatus.Forbidden);
      return true;
    }

    // ─── Business-hours gate (phase 4, additive) ──────────────────────
    // Outside the company's configured business hours, play the "company
    // closed" announcement instead of holding the caller for agents who aren't
    // on shift. With no policy configured the orchestrator reports open, so this
    // never fires and the queue behaves exactly as before.
    if (services.routing) {
      try {
        const decision = await services.routing.evaluate({
          callId: ctx.callId,
          callerNumber: caller,
          calledNumber: ctx.calledNumber,
          targetQueueId: queueId,
          preferQueue: true,
        });
        if (
          decision.type === DecisionType.PlayAnnouncement &&
          decision.reason === UnavailableReason.OutsideCompanyHours
        ) {
          console.log(`⛔ Queue [${queue.name}]: outside business hours → announcement`);
          services.db.updateCall(ctx.callId, { to: `queue:${queueId}`, status: 'missed' });
          await services.ivr.playUnavailable(ctx.req, ctx.res, await services.routing.announcement(decision.announcementKey));
          return true;
        }
      } catch (err: any) {
        console.warn('⚠️ Queue business-hours gate skipped:', err?.message || err);
      }
    }

    // ─── No-agents-online gate (phase 4, additive) ────────────────────
    // Distinct from "all agents busy": if nobody on the roster is even
    // registered, there is no point parking the caller on hold music until the
    // max-wait deadline — play the "no agents online" prompt and end. When at
    // least one agent is online (available OR busy) we fall through to the
    // normal enqueue/hold flow, whose timeout plays the "all agents busy" prompt.
    const availability = await services.queue.agentAvailability(queueId);
    if (availability.online === 0) {
      console.log(`📭 Queue [${queue.name}]: no agents online → announcement`);
      services.db.updateCall(ctx.callId, { to: `queue:${queueId}`, status: 'missed' });
      const noAgentsText = services.routing
        ? await services.routing.announcement('no_agents_online')
        : announcementText('no_agents_online');
      await services.ivr.playUnavailable(ctx.req, ctx.res, noAgentsText);
      return true;
    }

    const callerName = ctx.req.get('X-Display-Name') || ctx.req.callingName || caller;
    await services.queue.enqueue(queueId, ctx.callId, caller, callerName);
    services.db.updateCall(ctx.callId, { to: `queue:${queueId}`, status: 'answered' });
    console.log(`📞 Queue [${queue.name}]: ${caller} (${callerName}) entered queue ${queueId}`);

    const result = await services.ivr.enqueueCaller(ctx.req, ctx.res, {
      queueName: queue.name,
      moh: config.queue.moh,
      ringTimeoutMs: config.queue.ringTimeoutSecs * 1000,
      maxWaitMs: config.queue.maxWaitSecs * 1000,
      callerNumber: caller,
      callerName,
      // Claim the next agent via the queue's strategy (atomically, shared with
      // other engines), resolving their current SIP contact so we can ring
      // them. An agent with no live contact is released and skipped.
      nextAgent: async () => {
        const exclude = new Set<string>();
        for (let i = 0; i < queue.agents.length; i++) {
          const agent = await services.queue.nextAvailableAgent(queueId, exclude, ctx.callId);
          if (!agent) return null;
          const reg = services.db.getRegistration(agent.extension);
          const contactUri = reg?.contact.match(/<([^>]+)>/)?.[1] || reg?.contact;
          if (contactUri) {
            return { extension: agent.extension, contactUri, name: agent.name };
          }
          await services.queue.releaseRing(queueId, ctx.callId, agent.extension);
          exclude.add(agent.extension);
        }
        return null;
      },
      hooks: {
        onRingAgent: (ext) => track(services.queue.markCallerRinging(queueId, ctx.callId, ext)),
        onAgentNoAnswer: (ext) => track(services.queue.releaseRing(queueId, ctx.callId, ext)),
        onConnected: (ext) => track(services.queue.markCallerConnected(queueId, ctx.callId, ext)),
        onAbandoned: () => track(services.queue.dequeue(queueId, ctx.callId)),
        onTimeout: () => track(services.queue.dequeue(queueId, ctx.callId)),
        onEnded: () => track(services.queue.dequeue(queueId, ctx.callId)),
      },
    });

    switch (result.outcome) {
      case 'connected':
        services.db.updateCall(ctx.callId, { status: 'answered', to: `agent:${result.connectedAgent}` });
        break;
      case 'abandoned':
        services.db.updateCall(ctx.callId, { status: 'missed' });
        break;
      case 'timeout':
        services.db.updateCall(ctx.callId, { status: 'missed' });
        break;
      default:
        track(services.queue.dequeue(queueId, ctx.callId));
        services.db.updateCall(ctx.callId, { status: 'failed' });
    }
    return true;
  }
}

/** Queue state updates from media callbacks run in the background; log failures. */
function track(p: Promise<unknown>): void {
  p.catch((err: any) => console.warn(`⚠️  queue state update failed: ${err?.message}`));
}
