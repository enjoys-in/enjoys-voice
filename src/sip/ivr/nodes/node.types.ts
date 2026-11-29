import type { IvrGraphNode, IvrNodeData } from '../flow.types';
import type { FlowContext, FlowResult } from '../flow-context';

/** Continue at `next` (undefined = flow completed) or stop with a result. */
export type NodeOutcome = { next?: string } | { end: FlowResult };

export interface NodeExecutor<D extends IvrNodeData = IvrNodeData> {
  readonly kind: D['kind'];
  run(node: IvrGraphNode & { data: D }, ctx: FlowContext): Promise<NodeOutcome>;
}

export const next = (target?: string): NodeOutcome => ({ next: target });
export const end = (result: FlowResult): NodeOutcome => ({ end: result });

/** Typed helper so each node file gets its data type inferred. */
export function defineNode<D extends IvrNodeData>(executor: NodeExecutor<D>): NodeExecutor<D> {
  return executor;
}
