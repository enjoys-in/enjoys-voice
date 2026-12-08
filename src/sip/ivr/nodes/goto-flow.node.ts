import type { GotoFlowNodeData } from '../flow.types';
import { defineNode, next } from './node.types';

/** Hands the call to another enabled flow, keeping variables. Falls to `unavailable` otherwise. */
export const gotoFlowNode = defineNode<GotoFlowNodeData>({
  kind: 'goto_flow',
  async run(node, ctx) {
    const extension = node.data.extension?.trim();
    const unavailable = () => next(ctx.next(node.id, 'unavailable'));
    if (!extension || !ctx.services.flows) return unavailable();

    try {
      const target = await ctx.services.flows.load(extension);
      if (!target || !target.enabled || target.id === ctx.flow.id) {
        console.warn(`⚠️ IVR goto: flow ${extension} unavailable [${ctx.call.callId}]`);
        return unavailable();
      }
      return { jump: target };
    } catch (err: any) {
      console.warn(`⚠️ IVR goto: loading flow ${extension} failed: ${err?.message} [${ctx.call.callId}]`);
      return unavailable();
    }
  },
});
