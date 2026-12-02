import type { BusinessHoursNodeData } from '../flow.types';
import type { BusinessHoursStatus } from '../flow-context';
import { defineNode, next } from './node.types';

/**
 * Branches on the company schedule. A holiday falls back to the `closed`
 * branch when no `holiday` edge is wired; a schedule error counts as open.
 */
export const businessHoursNode = defineNode<BusinessHoursNodeData>({
  kind: 'business_hours',
  async run(node, ctx) {
    let status: BusinessHoursStatus = 'open';
    try {
      status = (await ctx.services.schedule?.businessHoursStatus()) ?? 'open';
    } catch (err: any) {
      console.warn(`⚠️ IVR business hours lookup failed, treating as open: ${err?.message} [${ctx.call.callId}]`);
    }
    ctx.setVar('business_hours', status);

    const target = ctx.next(node.id, status) ?? (status === 'holiday' ? ctx.next(node.id, 'closed') : undefined);
    return next(target);
  },
});
