import type { TransferNodeData } from '../flow.types';
import { defineNode, end } from './node.types';

export const transferNode = defineNode<TransferNodeData>({
  kind: 'transfer',
  async run(node, ctx) {
    const transferred = await ctx.media.transfer({
      department: node.data.department,
      extension: node.data.extension,
      ringSeconds: node.data.ringSeconds,
    });
    return end(transferred ? 'transferred' : 'announced');
  },
});
