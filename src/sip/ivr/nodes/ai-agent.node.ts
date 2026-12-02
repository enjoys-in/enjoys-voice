import type { AiAgentNodeData } from '../flow.types';
import { defineNode, end, next } from './node.types';

/** Hands the call to an AI agent; the agent owns it until hangup. */
export const aiAgentNode = defineNode<AiAgentNodeData>({
  kind: 'ai_agent',
  async run(node, ctx) {
    const agentId = node.data.agentId?.trim();
    if (agentId && ctx.media.aiAgent && (await ctx.media.aiAgent(agentId))) return end('completed');

    console.warn(`⚠️ IVR ai_agent: agent "${agentId ?? ''}" unavailable [${ctx.call.callId}]`);
    if (ctx.media.isHungUp()) return end('hangup');
    return next(ctx.next(node.id, 'unavailable'));
  },
});
