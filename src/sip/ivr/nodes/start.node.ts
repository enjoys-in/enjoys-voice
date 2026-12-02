import type { StartNodeData } from '../flow.types';
import { defineNode, next } from './node.types';

export const startNode = defineNode<StartNodeData>({
  kind: 'start',
  async run(node, ctx) {
    const greeting = ctx.prompt(node.data.greeting);
    if (greeting) await ctx.media.play(greeting);
    return next(ctx.next(node.id));
  },
});
