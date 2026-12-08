import type { EmailNodeData } from '../flow.types';
import { defineNode, next } from './node.types';

/** Sends an email through an `email` connector, then continues regardless of outcome. */
export const emailNode = defineNode<EmailNodeData>({
  kind: 'email',
  async run(node, ctx) {
    const data = node.data;
    await ctx.services.connectors.run(
      data.connectorId ?? '',
      'email',
      {
        to: ctx.render(data.to ?? ''),
        subject: ctx.render(data.subject ?? ''),
        body: ctx.render(data.body ?? ''),
      },
      ctx.call.callId,
    );
    return next(ctx.next(node.id));
  },
});
