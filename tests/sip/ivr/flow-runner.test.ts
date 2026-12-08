import { describe, expect, test } from 'bun:test';
import { runFlow } from '@/sip/ivr/flow-runner';
import type { IvrFlowGraph, IvrGraphEdge, IvrGraphNode, IvrNodeData } from '@/sip/ivr/flow.types';

const say = (text: string) => ({ mode: 'tts' as const, text });

function node(id: string, data: IvrNodeData): IvrGraphNode {
  return { id, data };
}

function edge(source: string, target: string, sourceHandle?: string): IvrGraphEdge {
  return { source, target, sourceHandle };
}

function flow(nodes: IvrGraphNode[], edges: IvrGraphEdge[]): IvrFlowGraph {
  return { id: 'f1', name: 'test', extension: '5000', enabled: true, nodes, edges };
}

interface Script {
  digits?: string[];
  transferResult?: boolean;
  hangUpAfterPlays?: number;
}

async function run(graph: IvrFlowGraph, script: Script = {}) {
  const played: string[] = [];
  const collected: string[] = [];
  const transfers: unknown[] = [];
  const voicemails: unknown[] = [];
  const emails: unknown[] = [];
  const digits = [...(script.digits ?? [])];

  const result = await runFlow(
    graph,
    { callId: 'c1', callerNumber: '+919000000001', dialedNumber: '5000' },
    {
      play: async (file) => { played.push(file); },
      collect: async (prompt) => { collected.push(prompt); return digits.shift() ?? ''; },
      collectDigits: async (prompt) => { collected.push(prompt); return digits.shift() ?? ''; },
      voicemail: async (mailbox, opts) => { voicemails.push({ mailbox, ...opts }); },
      transfer: async (opts) => { transfers.push(opts); return script.transferResult ?? true; },
      isHungUp: () => script.hangUpAfterPlays !== undefined && played.length >= script.hangUpAfterPlays,
    },
    {
      connectors: {
        run: async (connectorId, type, payload) => {
          if (type === 'email') emails.push({ connectorId, ...(payload as object) });
          return { ok: true };
        },
      },
    },
  );
  return { result, played, collected, transfers, voicemails, emails };
}

const start = node('start', { kind: 'start', greeting: say('Welcome') });

describe('runFlow', () => {
  test('plays greeting and messages in order, then hangs up', async () => {
    const r = await run(flow(
      [start, node('p', { kind: 'play', prompt: say('Hello') }), node('h', { kind: 'hangup' })],
      [edge('start', 'p'), edge('p', 'h')],
    ));
    expect(r.result).toBe('hangup');
    expect(r.played).toEqual(['say:Welcome', 'say:Hello']);
  });

  test('ends as completed at a dead end', async () => {
    const r = await run(flow([start], []));
    expect(r.result).toBe('completed');
  });

  test('routes a menu digit through its option handle', async () => {
    const menu = node('m', {
      kind: 'menu',
      prompt: say('Press 1 or 2'),
      options: [{ id: 'o1', digit: '1' }, { id: 'o2', digit: '2' }],
    });
    const r = await run(
      flow(
        [start, menu, node('sales', { kind: 'transfer', department: 'sales' }), node('support', { kind: 'transfer', department: 'support' })],
        [edge('start', 'm'), edge('m', 'sales', 'o1'), edge('m', 'support', 'o2')],
      ),
      { digits: ['2'] },
    );
    expect(r.result).toBe('transferred');
    expect(r.collected).toEqual(['say:Press 1 or 2']);
    expect(r.transfers).toEqual([{ department: 'support', extension: undefined, ringSeconds: undefined }]);
  });

  test('menu without input plays the invalid prompt and takes the first out-edge', async () => {
    const menu = node('m', {
      kind: 'menu',
      prompt: say('Choose'),
      invalidPrompt: say('Sorry'),
      options: [{ id: 'o1', digit: '1' }],
    });
    const r = await run(
      flow([start, menu, node('h', { kind: 'hangup' })], [edge('start', 'm'), edge('m', 'h', 'o1')]),
      { digits: [''] },
    );
    expect(r.result).toBe('hangup');
    expect(r.played).toEqual(['say:Welcome', 'say:Sorry']);
  });

  test('condition follows labelled true/false handles', async () => {
    const cond = (value: string) => node('c', {
      kind: 'condition', variable: 'caller_id', operator: 'starts_with', value,
    });
    const graph = (value: string) => flow(
      [start, cond(value), node('yes', { kind: 'hangup' }), node('no', { kind: 'voicemail' })],
      [edge('start', 'c'), edge('c', 'no', 'false'), edge('c', 'yes', 'true')],
    );
    expect((await run(graph('+91'))).result).toBe('hangup');
    expect((await run(graph('+1'))).result).toBe('voicemail');
  });

  test('condition falls back to positional edges without handles', async () => {
    const graph = flow(
      [start, node('c', { kind: 'condition', variable: 'dialed_number', operator: 'eq', value: '9999' }),
        node('first', { kind: 'hangup' }), node('second', { kind: 'voicemail' })],
      [edge('start', 'c'), edge('c', 'first'), edge('c', 'second')],
    );
    expect((await run(graph)).result).toBe('voicemail');
  });

  test('a gated transfer ends as announced', async () => {
    const r = await run(
      flow([start, node('t', { kind: 'transfer', department: 'sales' })], [edge('start', 't')]),
      { transferResult: false },
    );
    expect(r.result).toBe('announced');
  });

  test('voicemail defaults the mailbox to the dialed number', async () => {
    const r = await run(flow(
      [start, node('v', { kind: 'voicemail', maxSeconds: 60, greeting: say('Leave a message') })],
      [edge('start', 'v')],
    ));
    expect(r.result).toBe('voicemail');
    expect(r.voicemails).toEqual([{ mailbox: '5000', greeting: 'say:Leave a message', maxSeconds: 60 }]);
  });

  test('email substitutes call variables and continues', async () => {
    const menu = node('m', { kind: 'menu', prompt: say('Pick'), options: [{ id: 'o1', digit: '1' }] });
    const mail = node('e', {
      kind: 'email', connectorId: '7', to: 'ops@example.com',
      subject: 'Call from ${caller_id}', body: 'Pressed ${last_digit} (${digits}) on ${dialed_number}',
    });
    const r = await run(
      flow([start, menu, mail, node('h', { kind: 'hangup' })], [edge('start', 'm'), edge('m', 'e', 'o1'), edge('e', 'h')]),
      { digits: ['1'] },
    );
    expect(r.result).toBe('hangup');
    expect(r.emails).toEqual([{
      connectorId: '7', to: 'ops@example.com',
      subject: 'Call from +919000000001', body: 'Pressed 1 (1) on 5000',
    }]);
  });

  test('meeting join bridges to the selected provider', async () => {
    const meeting = node('mj', {
      kind: 'meeting_join', joinType: 'external',
      providers: [{ digit: '1', domain: 'zoomcrc.com' }],
    });
    const r = await run(
      flow([start, meeting], [edge('start', 'mj')]),
      { digits: ['1', '123456'] },
    );
    expect(r.result).toBe('transferred');
    expect(r.transfers).toEqual([{ extension: '123456@zoomcrc.com', isExternalSip: true }]);
  });

  test('stops as soon as the caller hangs up', async () => {
    const r = await run(
      flow([start, node('p', { kind: 'play', prompt: say('Never') }), node('v', { kind: 'voicemail' })],
        [edge('start', 'p'), edge('p', 'v')]),
      { hangUpAfterPlays: 1 },
    );
    expect(r.result).toBe('hangup');
    expect(r.played).toEqual(['say:Welcome']);
  });

  test('errors without a start node, on unknown kinds, and on cycles', async () => {
    expect((await run(flow([node('p', { kind: 'play' })], []))).result).toBe('error');
    expect((await run(flow([start, node('x', { kind: 'nope' } as never)], [edge('start', 'x')]))).result).toBe('error');
    const loop = flow(
      [start, node('a', { kind: 'play' }), node('b', { kind: 'play' })],
      [edge('start', 'a'), edge('a', 'b'), edge('b', 'a')],
    );
    expect((await run(loop)).result).toBe('error');
  });
});
