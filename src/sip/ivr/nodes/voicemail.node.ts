import type { VoicemailNodeData } from '../flow.types';
import { defineNode, end } from './node.types';

export const voicemailNode = defineNode<VoicemailNodeData>({
  kind: 'voicemail',
  async run(node, ctx) {
    const mailbox = node.data.mailbox?.trim() || ctx.call.dialedNumber;
    await ctx.media.voicemail(mailbox, {
      greeting: ctx.prompt(node.data.greeting) ?? undefined,
      maxSeconds: node.data.maxSeconds,
    });
    return end('voicemail');
  },
});
