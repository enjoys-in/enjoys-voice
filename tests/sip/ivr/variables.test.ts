import { describe, expect, test } from 'bun:test';
import { runFlow } from '@/sip/ivr/flow-runner';
import type { IvrFlowGraph, IvrGraphNode } from '@/sip/ivr/flow.types';

async function run(nodes: IvrGraphNode[], edges: IvrFlowGraph['edges'], entries: string[] = []) {
  const played: string[] = [];
  const queue = [...entries];
  const result = await runFlow(
    { id: 'f', name: 'vars', extension: '5000', enabled: true, nodes, edges },
    { callId: 'c', callerNumber: '1001', dialedNumber: '5000' },
    {
      play: async (f) => { played.push(f); },
      collect: async () => '',
      collectDigits: async () => queue.shift() ?? '',
      voicemail: async () => {},
      transfer: async () => true,
      isHungUp: () => false,
    },
    { connectors: { run: async () => ({ ok: true }) } },
  );
  return { result, played };
}

const start: IvrGraphNode = { id: 's', data: { kind: 'start' } };

describe('flow variables', () => {
  test('set_variable assigns in order and prompts speak ${vars}', async () => {
    const r = await run(
      [
        start,
        { id: 'v', data: { kind: 'set_variable', assignments: [
          { variable: 'tier', value: 'gold' },
          { variable: 'greeting', value: 'Hi ${tier} member ${caller_id}' },
          { variable: 'caller_id', value: 'hacked' },
        ] } },
        { id: 'p', data: { kind: 'play', prompt: { mode: 'tts', text: '${greeting}. Unknown: ${nope}.' } } },
      ],
      [{ source: 's', target: 'v' }, { source: 'v', target: 'p' }],
    );
    expect(r.result).toBe('completed');
    expect(r.played).toEqual(['say-once:Hi gold member 1001. Unknown: .']);
  });

  test('custom condition reads a collected variable', async () => {
    const graph = (entry: string) => run(
      [
        start,
        { id: 'c', data: { kind: 'collect', variable: 'pin', minDigits: 4, maxDigits: 4 } },
        { id: 'if', data: { kind: 'condition', variable: 'custom', customVariable: 'pin', operator: 'eq', value: '4321' } },
        { id: 'yes', data: { kind: 'transfer', department: 'vip' } },
        { id: 'no', data: { kind: 'hangup' } },
      ],
      [
        { source: 's', target: 'c' },
        { source: 'c', target: 'if', sourceHandle: 'success' },
        { source: 'if', target: 'yes', sourceHandle: 'true' },
        { source: 'if', target: 'no', sourceHandle: 'false' },
      ],
      [entry],
    );
    expect((await graph('4321')).result).toBe('transferred');
    expect((await graph('1111')).result).toBe('hangup');
  });

  test('custom condition on an unset variable compares against empty', async () => {
    const r = await run(
      [
        start,
        { id: 'if', data: { kind: 'condition', variable: 'custom', customVariable: 'missing', operator: 'eq', value: '' } },
        { id: 'yes', data: { kind: 'hangup' } },
        { id: 'no', data: { kind: 'voicemail' } },
      ],
      [
        { source: 's', target: 'if' },
        { source: 'if', target: 'yes', sourceHandle: 'true' },
        { source: 'if', target: 'no', sourceHandle: 'false' },
      ],
    );
    expect(r.result).toBe('hangup');
  });
});
