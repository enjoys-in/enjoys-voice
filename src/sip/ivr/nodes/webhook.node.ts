import type { WebhookNodeData } from '../flow.types';
import type { FlowContext } from '../flow-context';
import type { WebhookResponse } from '../connectors';
import { getPath, toVarString } from '../helpers';
import { defineNode, next } from './node.types';

/** Calls a webhook connector, maps response fields into vars, then branches success / failure. */
export const webhookNode = defineNode<WebhookNodeData>({
  kind: 'webhook',
  async run(node, ctx) {
    const data = node.data;
    const failure = () => next(ctx.next(node.id, 'failure'));

    const body = buildBody(data.body, ctx);
    if (!body) {
      console.warn(`⚠️ IVR webhook: body is not a JSON object after substitution [${node.id}] [${ctx.call.callId}]`);
      return failure();
    }

    const res = await ctx.services.connectors.run<WebhookResponse>(
      data.connectorId ?? '',
      'webhook',
      { body, timeoutMs: data.timeoutMs },
      ctx.call.callId,
    );
    if (!res.ok || !res.data) return failure();

    ctx.setVar('http_status', String(res.data.status));
    for (const { variable, path } of data.assign ?? []) {
      ctx.setVar(variable, toVarString(getPath(res.data.data, path)));
    }
    return next(ctx.next(node.id, 'success'));
  },
});

function buildBody(template: string | undefined, ctx: FlowContext): Record<string, unknown> | undefined {
  if (!template?.trim()) {
    return { event: 'ivr.webhook', call_id: ctx.call.callId, flow: ctx.flow.name, ...ctx.vars };
  }
  try {
    const parsed = JSON.parse(ctx.renderJson(template));
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : undefined;
  } catch {
    return undefined;
  }
}
