import { describe, expect, test } from 'bun:test';
import { runFlow } from '@/sip/ivr/flow-runner';
import { createNodeRegistry, defineNode, next } from '@/sip/ivr/nodes';
import { ConnectorRunner, type ConnectorHandler } from '@/sip/ivr/connectors';
import type { IvrFlowGraph, IvrNodeData } from '@/sip/ivr/flow.types';

const media = {
  play: async () => {},
  collect: async () => '',
  collectDigits: async () => '',
  voicemail: async () => {},
  transfer: async () => true,
  isHungUp: () => false,
};
const services = { connectors: { run: async () => ({ ok: true }) } };

describe('node registry', () => {
  test('runs a custom node without touching the runner', async () => {
    const seen: string[] = [];
    const tagNode = defineNode<IvrNodeData>({
      kind: 'tag' as IvrNodeData['kind'],
      async run(node, ctx) {
        ctx.vars.tag = 'vip';
        seen.push(ctx.render('${caller_id}:${tag}'));
        return next(ctx.next(node.id));
      },
    });
    const flow: IvrFlowGraph = {
      id: 'f', name: 'custom', extension: '5000', enabled: true,
      nodes: [
        { id: 's', data: { kind: 'start' } },
        { id: 't', data: { kind: 'tag' } as unknown as IvrNodeData },
        { id: 'h', data: { kind: 'hangup' } },
      ],
      edges: [{ source: 's', target: 't' }, { source: 't', target: 'h' }],
    };

    const result = await runFlow(
      flow,
      { callId: 'c', callerNumber: '1001', dialedNumber: '5000' },
      media,
      services,
      createNodeRegistry([tagNode]),
    );
    expect(result).toBe('hangup');
    expect(seen).toEqual(['1001:vip']);
  });

  test('rejects duplicate node kinds', () => {
    const dup = defineNode<IvrNodeData>({ kind: 'play', run: async () => next() });
    expect(() => createNodeRegistry([dup])).toThrow('already registered');
  });
});

describe('ConnectorRunner', () => {
  const sent: unknown[] = [];
  const email: ConnectorHandler = { type: 'email', send: async (_cfg, payload) => { sent.push(payload); } };
  const connectors: Record<number, any> = {
    1: { id: 1, name: 'smtp', type: 'email', enabled: true, config: {} },
    2: { id: 2, name: 'off', type: 'email', enabled: false, config: {} },
    3: { id: 3, name: 'hook', type: 'webhook', enabled: true, config: {} },
  };
  const runner = new ConnectorRunner(async (id) => connectors[id], [email]);

  test('sends through an enabled connector of the right type', async () => {
    expect((await runner.run('1', 'email', { to: 'a@b.c' }, 'c')).ok).toBe(true);
    expect(sent).toEqual([{ to: 'a@b.c' }]);
  });

  test('skips missing, disabled, mismatched or unhandled connectors', async () => {
    expect((await runner.run('', 'email', {}, 'c')).ok).toBe(false);
    expect((await runner.run('9', 'email', {}, 'c')).ok).toBe(false);
    expect((await runner.run('2', 'email', {}, 'c')).ok).toBe(false);
    expect((await runner.run('3', 'email', {}, 'c')).ok).toBe(false);
    expect((await runner.run('3', 'webhook', {}, 'c')).ok).toBe(false);
    expect(sent).toHaveLength(1);
  });

  test('never throws when a handler fails', async () => {
    const failing = new ConnectorRunner(async (id) => connectors[id], [
      { type: 'email', send: async () => { throw new Error('smtp down'); } },
    ]);
    expect((await failing.run('1', 'email', {}, 'c')).ok).toBe(false);
  });
});
