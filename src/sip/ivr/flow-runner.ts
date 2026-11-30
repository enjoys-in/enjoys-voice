/**
 * IVR flow interpreter. Walks an `IvrFlowGraph` from its start node, handing
 * each node to the executor registered for its kind (see ./nodes). Executors do
 * all media I/O through injected handlers, so this module stays free of any
 * FreeSWITCH coupling and is unit-testable.
 */
import type { IvrFlowGraph, IvrGraphNode } from './flow.types';
import { FlowContext, type FlowResult, type FlowRunnerContext, type FlowRunnerHandlers, type FlowServices } from './flow-context';
import { findStart, nodeKind } from './helpers';
import { createNodeRegistry, type NodeRegistry } from './nodes';

/** Hard ceiling on node hops so a cyclic graph can never loop forever. */
const MAX_HOPS = 50;

const defaultRegistry = createNodeRegistry();

export async function runFlow(
  flow: IvrFlowGraph,
  call: FlowRunnerContext,
  media: FlowRunnerHandlers,
  services: FlowServices,
  registry: NodeRegistry = defaultRegistry,
): Promise<FlowResult> {
  const start = findStart(flow.nodes);
  if (!start) {
    console.warn(`⚠️ IVR flow "${flow.name}" has no start node [${call.callId}]`);
    return 'error';
  }

  const byId = new Map<string, IvrGraphNode>(flow.nodes.map((n) => [n.id, n]));
  const ctx = new FlowContext(flow, call, media, services);
  let current: IvrGraphNode | undefined = start;

  for (let hop = 0; hop < MAX_HOPS && current; hop++) {
    if (media.isHungUp()) {
      console.log(`📴 IVR flow: caller hung up — stopping [${call.callId}]`);
      return 'hangup';
    }

    const kind = nodeKind(current) ?? '';
    const executor = registry.get(kind);
    if (!executor) {
      console.warn(`⚠️ IVR flow: unknown node kind "${kind}" [${current.id}] [${call.callId}]`);
      return 'error';
    }

    const outcome = await executor.run(current, ctx);
    if ('end' in outcome) return outcome.end;
    current = outcome.next ? byId.get(outcome.next) : undefined;
  }

  if (current) {
    console.warn(`⚠️ IVR flow "${flow.name}" exceeded ${MAX_HOPS} hops [${call.callId}]`);
    return 'error';
  }
  return 'completed';
}

export { FlowContext } from './flow-context';
export type {
  BusinessHoursStatus,
  BusinessSchedule,
  CollectDigitsOptions,
  FlowResult,
  FlowRunnerContext,
  FlowRunnerHandlers,
  FlowServices,
} from './flow-context';
export * from './helpers';
