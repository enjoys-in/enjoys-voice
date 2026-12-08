import type { SetVariableNodeData } from '../flow.types';
import { defineNode, next } from './node.types';

/** Assigns flow variables in order, so later values can use earlier ones. */
export const setVariableNode = defineNode<SetVariableNodeData>({
  kind: 'set_variable',
  async run(node, ctx) {
    for (const { variable, value } of node.data.assignments ?? []) {
      ctx.setVar(variable, ctx.render(value ?? ''));
    }
    return next(ctx.next(node.id));
  },
});
