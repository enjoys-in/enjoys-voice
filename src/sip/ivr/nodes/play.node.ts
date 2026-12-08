import type { PlayNodeData } from '../flow.types';
import { defineNode, next } from './node.types';

export const playNode = defineNode<PlayNodeData>({
  kind: 'play',
  async run(node, ctx) {
    const prompt = ctx.prompt(node.data.prompt);
    if (prompt) await ctx.media.play(prompt);
    return next(ctx.next(node.id));
  },
});
