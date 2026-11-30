import type { ConferenceJoinNodeData } from '../flow.types';
import type { FlowContext } from '../flow-context';
import { defineNode, end, next } from './node.types';

const ROOM_PROMPT = 'say:Please enter the conference room number, followed by the pound key.';
const PIN_PROMPT = 'say:Please enter the conference PIN, followed by the pound key.';
const BLOCKED = 'say:Too many incorrect attempts. Please try again later.';
const MAX_TRIES = 5;
const REFUSED = {
  locked: 'say:This conference is locked.',
  full: 'say:This conference is full.',
  blocked: BLOCKED,
} as const;

/**
 * Asks a phone caller for a room number and PIN, then puts them in that
 * conference until they hang up. Takes `failed` after too many wrong entries,
 * or when the room is locked, full or conferencing is unavailable.
 */
export const conferenceJoinNode = defineNode<ConferenceJoinNodeData>({
  kind: 'conference_join',
  async run(node, ctx) {
    const failed = next(ctx.next(node.id, 'failed'));
    const rooms = ctx.services.conferences;
    if (!rooms || !ctx.media.joinConference) {
      console.warn(`⚠️ IVR conference_join: conferencing unavailable [${ctx.call.callId}]`);
      return failed;
    }

    if (await rooms.callerBlocked()) {
      await ctx.media.play(BLOCKED);
      return failed;
    }

    const tries = Math.min(Math.max(node.data.tries ?? 3, 1), MAX_TRIES);
    for (let attempt = 1; attempt <= tries; attempt++) {
      const roomId = await askDigits(ctx, ctx.prompt(node.data.roomPrompt) ?? ROOM_PROMPT, 'conference room');
      if (ctx.media.isHungUp()) return end('hangup');
      const pin = roomId ? await askDigits(ctx, ctx.prompt(node.data.pinPrompt) ?? PIN_PROMPT, 'conference PIN') : '';
      if (ctx.media.isHungUp()) return end('hangup');

      const admission = roomId && pin ? await rooms.admitGuest(roomId, pin) : 'invalid';
      if (admission === 'ok') {
        ctx.setVar('conference_room', roomId);
        await ctx.media.play('say:Joining the conference.');
        if (await ctx.media.joinConference(roomId)) return end('completed');
        return ctx.media.isHungUp() ? end('hangup') : failed;
      }
      if (admission !== 'invalid') {
        await ctx.media.play(REFUSED[admission]);
        return failed;
      }

      console.warn(`⚠️ IVR conference_join: invalid room or PIN (attempt ${attempt}/${tries}) [${ctx.call.callId}]`);
      await ctx.media.play('say:That room number or PIN is not valid.');
    }
    return failed;
  },
});

function askDigits(ctx: FlowContext, prompt: string, label: string): Promise<string> {
  return ctx.media.collectDigits(prompt, {
    maxDigits: 6,
    terminator: '#',
    firstDigitMs: 10_000,
    interDigitMs: 4000,
    label,
  });
}
