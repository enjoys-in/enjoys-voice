import type { MeetingJoinNodeData } from '../flow.types';
import type { FlowContext } from '../flow-context';
import { substituteVars } from '../helpers';
import { defineNode, end, next, type NodeOutcome } from './node.types';

type Resolution = { target: string } | { outcome: NodeOutcome };

/** Collects a meeting id (internal API lookup or external provider domain) and bridges to it. */
export const meetingJoinNode = defineNode<MeetingJoinNodeData>({
  kind: 'meeting_join',
  async run(node, ctx) {
    const fallback = next(ctx.next(node.id));
    const resolution = node.data.joinType === 'external'
      ? await externalTarget(node.data, ctx, fallback)
      : await internalTarget(node.data, ctx, fallback);

    if ('outcome' in resolution) return resolution.outcome;
    if (!resolution.target) {
      await ctx.media.play('say:We could not verify that meeting ID.');
      return fallback;
    }
    await ctx.media.transfer({ extension: resolution.target, isExternalSip: true });
    return end('transferred');
  },
});

async function internalTarget(data: MeetingJoinNodeData, ctx: FlowContext, fallback: NodeOutcome): Promise<Resolution> {
  const meetingId = await ctx.media.collect(
    ctx.prompt(data.prompt) ?? 'say:Please enter the meeting ID.',
    { tries: 3, waitMs: 10000, label: 'meeting_join_internal' },
  );
  if (ctx.media.isHungUp()) return { outcome: end('hangup') };
  if (!meetingId) return { outcome: fallback };

  ctx.recordInput(meetingId);
  return { target: data.apiUrl ? await lookupMeeting(data, meetingId, ctx) : '' };
}

async function externalTarget(data: MeetingJoinNodeData, ctx: FlowContext, fallback: NodeOutcome): Promise<Resolution> {
  const providerDigit = (await ctx.media.collect(
    ctx.prompt(data.providerPrompt) ?? 'say:Please select a provider.',
    { tries: 3, waitMs: 5000, label: 'meeting_provider' },
  )).charAt(0);
  if (ctx.media.isHungUp()) return { outcome: end('hangup') };
  if (!providerDigit) return { outcome: fallback };

  const provider = (data.providers ?? []).find((p) => p.digit === providerDigit);
  if (!provider?.domain) {
    await ctx.media.play('say:Invalid selection.');
    return { outcome: fallback };
  }

  const meetingId = await ctx.media.collect(
    ctx.prompt(data.idPrompt) ?? 'say:Please enter the meeting ID.',
    { tries: 3, waitMs: 10000, label: 'meeting_join_external' },
  );
  if (ctx.media.isHungUp()) return { outcome: end('hangup') };
  if (!meetingId) return { outcome: fallback };

  ctx.recordInput(meetingId);
  return { target: `${meetingId}@${provider.domain}` };
}

/** Resolve a meeting id to a SIP target via the node's API (`{ success, result }`). */
async function lookupMeeting(data: MeetingJoinNodeData, meetingId: string, ctx: FlowContext): Promise<string> {
  const url = substituteVars(data.apiUrl ?? '', {
    digits: meetingId,
    meetingId,
    caller_id: ctx.call.callerNumber,
  });
  try {
    const res = await fetch(url, { method: data.method ?? 'GET' });
    if (!res.ok) return '';
    const json = (await res.json()) as { success?: boolean; result?: unknown };
    return json.success && json.result ? String(json.result) : '';
  } catch (err: any) {
    console.warn(`⚠️ IVR flow meeting_join API error: ${err?.message}`);
    return '';
  }
}
