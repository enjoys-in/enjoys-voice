import { describe, expect, test } from 'bun:test';
import { runFlow } from '@/sip/ivr/flow-runner';
import type { FlowLoader } from '@/sip/ivr/flow-runner';
import type { IvrFlowGraph } from '@/sip/ivr/flow.types';

const media = {
  play: async () => {},
  collect: async () => '',
  collectDigits: async () => '',
  voicemail: async () => {},
  transfer: async () => true,
  isHungUp: () => false,
};

function gotoFlow(id: string, extension: string, target: string): IvrFlowGraph {
  return {
    id, name: id, extension, enabled: true,
    nodes: [
      { id: 's', data: { kind: 'start' } },
      { id: 'set', data: { kind: 'set_variable', assignments: [{ variable: `from_${id}`, value: 'yes' }] } },
      { id: 'g', data: { kind: 'goto_flow', extension: target } },
      { id: 'u', data: { kind: 'voicemail' } },
    ],
    edges: [
      { source: 's', target: 'set' },
      { source: 'set', target: 'g' },
      { source: 'g', target: 'u', sourceHandle: 'unavailable' },
    ],
  };
}

const shared: IvrFlowGraph = {
  id: 'shared', name: 'shared', extension: '6000', enabled: true,
  nodes: [
    { id: 's', data: { kind: 'start' } },
    { id: 'if', data: { kind: 'condition', variable: 'custom', customVariable: 'from_main', operator: 'eq', value: 'yes' } },
    { id: 'yes', data: { kind: 'transfer', department: 'support' } },
    { id: 'no', data: { kind: 'hangup' } },
  ],
  edges: [
    { source: 's', target: 'if' },
    { source: 'if', target: 'yes', sourceHandle: 'true' },
    { source: 'if', target: 'no', sourceHandle: 'false' },
  ],
};

const loader = (flows: IvrFlowGraph[]): FlowLoader => ({
  load: async (ext) => flows.find((f) => f.extension === ext),
});

const run = (flow: IvrFlowGraph, flows?: FlowLoader) =>
  runFlow(flow, { callId: 'c', callerNumber: '1001', dialedNumber: '5000' }, media, {
    connectors: { run: async () => ({ ok: true }) },
    flows,
  });

describe('goto_flow node', () => {
  test('continues in the target flow with variables carried over', async () => {
    expect(await run(gotoFlow('main', '5000', '6000'), loader([shared]))).toBe('transferred');
  });

  test('unknown target, self-jump or no loader take the unavailable branch', async () => {
    expect(await run(gotoFlow('main', '5000', '7777'), loader([shared]))).toBe('voicemail');
    const self = gotoFlow('main', '5000', '5000');
    expect(await run(self, loader([self]))).toBe('voicemail');
    expect(await run(gotoFlow('main', '5000', '6000'))).toBe('voicemail');
  });

  test('flows that jump back and forth stop with an error', async () => {
    const a = gotoFlow('a', '5000', '5001');
    const b = gotoFlow('b', '5001', '5000');
    expect(await run(a, loader([a, b]))).toBe('error');
  });
});
