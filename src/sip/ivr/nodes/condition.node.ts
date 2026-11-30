import type { ConditionNodeData } from '../flow.types';
import { evaluateCondition } from '../helpers';
import { defineNode, next } from './node.types';

export const conditionNode = defineNode<ConditionNodeData>({
  kind: 'condition',
  async run(node, ctx) {
    const truthy = evaluateCondition(node.data, {
      callerId: ctx.call.callerNumber,
      dialedNumber: ctx.call.dialedNumber,
      lastDigit: ctx.vars.last_digit,
      digits: ctx.vars.digits,
      vars: ctx.vars,
    });
    const outs = ctx.outEdges(node.id);
    const labelled = outs.find((e) => (e.sourceHandle ?? '') === (truthy ? 'true' : 'false'));
    // Unlabelled handles fall back to position: 1st = true, 2nd = false.
    const chosen = labelled ?? outs[truthy ? 0 : 1] ?? outs[0];
    return next(chosen?.target);
  },
});
