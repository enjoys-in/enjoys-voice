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

/** Hard ceiling on node hops (across jumps) so a cyclic graph can never loop forever. */
const MAX_HOPS = 50;
/** Ceiling on Go-to-flow jumps per call, so flows can't ping-pong. */
const MAX_JUMPS = 5;

const defaultRegistry = createNodeRegistry();

export async function runFlow(
  flow: IvrFlowGraph,
  call: FlowRunnerContext,
  media: FlowRunnerHandlers,
  services: FlowServices,
  registry: NodeRegistry = defaultRegistry,
): Promise<FlowResult> {
  let current = findStart(flow.nodes);
  if (!current) {
    console.warn(`⚠️ IVR flow "${flow.name}" has no start node [${call.callId}]`);
    return 'error';
  }

  let byId = indexNodes(flow);
  let jumps = 0;
  const ctx = new FlowContext(flow, call, media, services);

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

    if ('jump' in outcome) {
      const target = outcome.jump;
      current = findStart(target.nodes);
      if (++jumps > MAX_JUMPS || !current) {
        console.warn(`⚠️ IVR flow: cannot enter "${target.name}" (jumps=${jumps}) [${call.callId}]`);
        return 'error';
      }
      console.log(`↪️ IVR flow: "${ctx.flow.name}" → "${target.name}" [${call.callId}]`);
      ctx.enterFlow(target);
      byId = indexNodes(target);
      continue;
    }

    current = outcome.next ? byId.get(outcome.next) : undefined;
  }

  if (current) {
    console.warn(`⚠️ IVR flow "${ctx.flow.name}" exceeded ${MAX_HOPS} hops [${call.callId}]`);
    return 'error';
  }
  return 'completed';
}

function indexNodes(flow: IvrFlowGraph): Map<string, IvrGraphNode> {
  return new Map(flow.nodes.map((n) => [n.id, n]));
}

export { FlowContext } from './flow-context';
export type {
  BusinessHoursStatus,
  BusinessSchedule,
  CollectDigitsOptions,
  FlowLoader,
  FlowResult,
  FlowRunnerContext,
  FlowRunnerHandlers,
  FlowServices,
} from './flow-context';
export * from './helpers';
