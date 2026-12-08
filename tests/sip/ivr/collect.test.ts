import { describe, expect, test } from 'bun:test';
import { runFlow } from '@/sip/ivr/flow-runner';
import type { CollectDigitsOptions } from '@/sip/ivr/flow-runner';
import type { CollectNodeData, IvrFlowGraph } from '@/sip/ivr/flow.types';

function graph(collect: Partial<CollectNodeData>): IvrFlowGraph {
  return {
    id: 'f', name: 'collect', extension: '5000', enabled: true,
    nodes: [
      { id: 's', data: { kind: 'start' } },
      { id: 'c', data: { kind: 'collect', variable: 'account', prompt: { mode: 'tts', text: 'Enter account' }, ...collect } },
      { id: 'ok', data: { kind: 'email', connectorId: '1', body: '${account}|${digits}|${last_digit}' } },
      { id: 'bad', data: { kind: 'voicemail' } },
    ],
    edges: [
      { source: 's', target: 'c' },
      { source: 'c', target: 'ok', sourceHandle: 'success' },
      { source: 'c', target: 'bad', sourceHandle: 'invalid' },
    ],
  };
}

async function run(g: IvrFlowGraph, entries: string[], hangUp = false) {
  const queue = [...entries];
  const calls: CollectDigitsOptions[] = [];
  const played: string[] = [];
  const emails: string[] = [];
  const result = await runFlow(
    g,
    { callId: 'c', callerNumber: '1001', dialedNumber: '5000' },
    {
      play: async (f) => { played.push(f); },
      collect: async () => '',
      collectDigits: async (_prompt, opts) => { calls.push(opts); return queue.shift() ?? ''; },
      voicemail: async () => {},
      transfer: async () => true,
      isHungUp: () => hangUp && calls.length > 0,
    },
    {
      connectors: {
        run: async (_id, _type, payload) => {
          emails.push((payload as { body: string }).body);
          return { ok: true };
        },
      },
    },
  );
  return { result, calls, played, emails };
}

describe('collect node', () => {
  test('stores the entry in its variable and takes success', async () => {
    const r = await run(graph({ minDigits: 4, maxDigits: 6 }), ['123456']);
    expect(r.result).toBe('completed');
    expect(r.emails).toEqual(['123456|123456|6']);
    expect(r.calls[0]).toMatchObject({ maxDigits: 6, terminator: '#', firstDigitMs: 8000, interDigitMs: 3000 });
  });

  test('retries short or pattern-failing entries, then succeeds', async () => {
    const r = await run(
      graph({ minDigits: 4, pattern: '^9', tries: 3, invalidPrompt: { mode: 'tts', text: 'Try again' } }),
      ['12', '1234', '9876'],
    );
    expect(r.emails).toEqual(['9876|9876|6']);
    expect(r.played).toEqual(['say:Try again', 'say:Try again']);
  });

  test('takes invalid after the last failed try without replaying the invalid prompt', async () => {
    const r = await run(graph({ tries: 2, invalidPrompt: { mode: 'tts', text: 'Nope' } }), ['', '']);
    expect(r.result).toBe('voicemail');
    expect(r.calls).toHaveLength(2);
    expect(r.played).toEqual(['say:Nope']);
  });

  test('clamps limits and ignores a broken pattern', async () => {
    const r = await run(graph({ maxDigits: 500, minDigits: 0, pattern: '[' }), ['1']);
    expect(r.result).toBe('completed');
    expect(r.calls[0].maxDigits).toBe(32);
  });

  test('ends on hangup', async () => {
    expect((await run(graph({}), [''], true)).result).toBe('hangup');
  });
});
