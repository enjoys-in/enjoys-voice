import { afterAll, describe, expect, test } from 'bun:test';
import { WebSocket } from 'ws';
import { runFlow } from '@/sip/ivr/flow-runner';
import type { FlowRunnerHandlers } from '@/sip/ivr/flow-runner';
import type { IvrFlowGraph } from '@/sip/ivr/flow.types';
import { createAiHandlers } from '@/trunk/streaming/ai/ai.handlers';
import type { AiBrain, Transcriber } from '@/trunk/streaming/ai/brain';
import { MediaStreamServer } from '@/trunk/streaming/media-stream.server';
import { streamingConfig } from '@/trunk/streaming/config';
import type { MediaSession, StreamStartMeta } from '@/trunk/streaming/types';

const flow: IvrFlowGraph = {
  id: 'f', name: 'ai', extension: '5000', enabled: true,
  nodes: [
    { id: 's', data: { kind: 'start' } },
    { id: 'ai', data: { kind: 'ai_agent', agentId: '7' } },
    { id: 'vm', data: { kind: 'voicemail' } },
  ],
  edges: [
    { source: 's', target: 'ai' },
    { source: 'ai', target: 'vm', sourceHandle: 'unavailable' },
  ],
};

function media(overrides: Partial<FlowRunnerHandlers> = {}): FlowRunnerHandlers {
  return {
    play: async () => {},
    collect: async () => '',
    collectDigits: async () => '',
    voicemail: async () => {},
    transfer: async () => true,
    isHungUp: () => false,
    ...overrides,
  };
}

const run = (m: FlowRunnerHandlers) =>
  runFlow(flow, { callId: 'c', callerNumber: '1001', dialedNumber: '5000' }, m, {
    connectors: { run: async () => ({ ok: true }) },
  });

describe('ai_agent node', () => {
  test('hands the call to the agent and completes on hangup', async () => {
    const started: string[] = [];
    expect(await run(media({ aiAgent: async (id) => { started.push(id); return true; } }))).toBe('completed');
    expect(started).toEqual(['7']);
  });

  test('falls back to unavailable when the runtime is missing or refuses', async () => {
    expect(await run(media())).toBe('voicemail');
    expect(await run(media({ aiAgent: async () => false }))).toBe('voicemail');
  });
});

describe('AI pipeline on a one-way (FreeSWITCH) session', () => {
  test('speaks greeting and replies server-side and barges in on caller speech', async () => {
    let onFinal: (text: string) => void = () => {};
    const transcriber: Transcriber = {
      start: async (cb) => { onFinal = cb; },
      pushAudio: () => {},
      stop: async () => {},
    };
    let synthesized = 0;
    const brain: AiBrain = {
      createTranscriber: () => transcriber,
      responder: { respond: async (t) => `you said ${t}` },
      synthesizer: { synthesize: async () => { synthesized++; return Buffer.alloc(0); } },
      greeting: 'Hello',
    };
    const events: string[] = [];
    const session: MediaSession = {
      id: 's1', provider: 'freeswitch' as never, streamId: 'uuid-1',
      sendAudio: () => events.push('sendAudio'),
      speak: async (text) => { events.push(`speak:${text}`); },
      clearAudio: () => events.push('clear'),
      mark: () => {},
      close: () => {},
    };

    const handlers = createAiHandlers(brain);
    await handlers.onStart?.(session, { provider: 'freeswitch' as never, streamId: 'uuid-1', tracks: [], parameters: {} });
    onFinal('hi');
    await new Promise((r) => setTimeout(r, 10));

    expect(events).toEqual(['speak:Hello', 'clear', 'speak:you said hi']);
    expect(synthesized).toBe(0);
  });
});

describe('MediaStreamServer FreeSWITCH sessions', () => {
  const port = 39000 + Math.floor(Math.random() * 500);
  const original = streamingConfig.wsPort;
  const calls: string[] = [];
  let session: MediaSession | undefined;
  let meta: StreamStartMeta | undefined;

  streamingConfig.wsPort = port;
  const server = new MediaStreamServer(
    { onStart: (s, m) => { session = s; meta = m; } },
    {
      speak: async (uuid, text) => { calls.push(`speak:${uuid}:${text}`); },
      interrupt: (uuid) => { calls.push(`interrupt:${uuid}`); },
    },
  );
  server.start();

  afterAll(() => {
    server.stop();
    streamingConfig.wsPort = original;
  });

  test('route speak/clearAudio to the channel by uuid', async () => {
    await new Promise((r) => setTimeout(r, 50));
    const ws = new WebSocket(`ws://localhost:${port}/chan-uuid-9?provider=freeswitch&mode=ai&agentId=7`);
    await new Promise<void>((resolve, reject) => { ws.on('open', () => resolve()); ws.on('error', reject); });
    ws.send(Buffer.alloc(320));
    await new Promise((r) => setTimeout(r, 50));

    expect(meta?.parameters).toMatchObject({ mode: 'ai', agentId: '7' });
    await session!.speak!('Welcome');
    session!.clearAudio();
    expect(calls).toEqual(['speak:chan-uuid-9:Welcome', 'interrupt:chan-uuid-9']);
    ws.close();
  });
});
