import type { HangupNodeData } from '../flow.types';
import { defineNode, end } from './node.types';

export const hangupNode = defineNode<HangupNodeData>({
  kind: 'hangup',
  async run() {
    return end('hangup');
  },
});
