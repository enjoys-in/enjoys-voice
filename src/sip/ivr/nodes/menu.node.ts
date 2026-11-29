import type { MenuNodeData } from '../flow.types';
import { resolveMenuTarget } from '../helpers';
import { defineNode, end, next } from './node.types';

export const menuNode = defineNode<MenuNodeData>({
  kind: 'menu',
  async run(node, ctx) {
    const data = node.data;
    const prompt = ctx.prompt(data.prompt) ?? 'say:Please make a selection.';
    const valid = data.validDigits?.length
      ? data.validDigits
      : (data.options ?? []).map((o) => o.digit).join('');

    const digit = await ctx.media.collect(prompt, {
      valid,
      tries: data.tries ?? 2,
      waitMs: data.timeoutMs ?? 7000,
      label: 'menu',
    });
    // '' means either no input or a hangup; don't replay the invalid prompt to a dead channel.
    if (ctx.media.isHungUp()) return end('hangup');

    if (digit) {
      ctx.recordInput(digit);
      const target = resolveMenuTarget(data, ctx.flow.edges, node.id, digit);
      if (target) return next(target);
    }

    const invalid = ctx.prompt(data.invalidPrompt);
    if (invalid) await ctx.media.play(invalid);
    return next(ctx.next(node.id));
  },
});
