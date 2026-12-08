import { describe, expect, test } from 'bun:test';
import { createAiHandlers } from '@/trunk/streaming/ai/ai.handlers';
import type { AiBrain, Transcriber } from '@/trunk/streaming/ai/brain';
import type { MediaSession, StreamStartMeta, TranscriptLine } from '@/trunk/streaming/types';
import { streamCallId } from '@/trunk/streaming/types';

function fakeTranscriber() {
  let emit: (text: string) => void = () => {};
  const transcriber: Transcriber = {
    start: async (cb) => { emit = cb; },
    pushAudio: () => {},
    stop: async () => {},
  };
  return { transcriber, say: (text: string) => emit(text) };
}

const session: MediaSession = {
  id: 'sess-1', provider: 'freeswitch' as never, streamId: 'fs-uuid', callId: 'fs-uuid',
  sendAudio: () => {}, speak: async () => {}, clearAudio: () => {}, mark: () => {}, close: () => {},
};

const meta = (parameters: Record<string, string>): StreamStartMeta =>
  ({ provider: 'freeswitch' as never, streamId: 'fs-uuid', callId: 'fs-uuid', tracks: [], parameters });

describe('transcript events', () => {
  test('stream call id prefers the SIP Call-ID parameter', () => {
    expect(streamCallId(session, meta({ callId: 'sip-call-1' }))).toBe('sip-call-1');
    expect(streamCallId(session, meta({}))).toBe('fs-uuid');
  });

  test('AI sessions emit caller and agent lines (including the greeting)', async () => {
    const { transcriber, say } = fakeTranscriber();
    const brain: AiBrain = {
      createTranscriber: () => transcriber,
      responder: { respond: async (t) => `echo ${t}` },
      synthesizer: { synthesize: async () => Buffer.alloc(0) },
      greeting: 'Hi there',
    };
    const lines: TranscriptLine[] = [];
    const handlers = createAiHandlers(brain, (l) => lines.push(l));

    await handlers.onStart?.(session, meta({ callId: 'sip-call-1', mode: 'ai' }));
    say('book a table');
    await new Promise((r) => setTimeout(r, 10));

    expect(lines).toEqual([
      { callId: 'sip-call-1', speaker: 'agent', text: 'Hi there' },
      { callId: 'sip-call-1', speaker: 'caller', text: 'book a table' },
      { callId: 'sip-call-1', speaker: 'agent', text: 'echo book a table' },
    ]);
  });
});
