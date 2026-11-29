import type { CollectNodeData } from '../flow.types';
import { defineNode, end, next } from './node.types';

const MAX_DIGITS_LIMIT = 32;

/** Collects a multi-digit entry (account number, PIN, …) into a flow variable. */
export const collectNode = defineNode<CollectNodeData>({
  kind: 'collect',
  async run(node, ctx) {
    const data = node.data;
    const maxDigits = clamp(data.maxDigits ?? 10, 1, MAX_DIGITS_LIMIT);
    const minDigits = clamp(data.minDigits ?? 1, 1, maxDigits);
    const tries = clamp(data.tries ?? 2, 1, 5);
    const pattern = compile(data.pattern);
    const prompt = ctx.prompt(data.prompt) ?? 'say:Please enter your number, followed by the pound key.';
    const invalid = ctx.prompt(data.invalidPrompt);

    for (let attempt = 1; attempt <= tries; attempt++) {
      const digits = await ctx.media.collectDigits(prompt, {
        maxDigits,
        terminator: data.terminator ?? '#',
        firstDigitMs: data.timeoutMs ?? 8000,
        interDigitMs: data.interDigitMs ?? 3000,
        label: `collect ${data.variable || node.id}`,
      });
      if (ctx.media.isHungUp()) return end('hangup');

      if (digits.length >= minDigits && (!pattern || pattern.test(digits))) {
        ctx.recordInput(digits);
        if (data.variable) ctx.setVar(data.variable, digits);
        return next(ctx.next(node.id, 'success'));
      }
      if (invalid && attempt < tries) await ctx.media.play(invalid);
    }

    return next(ctx.next(node.id, 'invalid'));
  },
});

function clamp(n: number, min: number, max: number): number {
  return Math.min(Math.max(Math.trunc(n) || min, min), max);
}

function compile(pattern?: string): RegExp | undefined {
  if (!pattern) return undefined;
  try {
    return new RegExp(pattern);
  } catch {
    return undefined;
  }
}
