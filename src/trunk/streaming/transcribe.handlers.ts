// Live call transcription: one streaming Transcriber per media session,
// provider chosen by LIVE_STT_PROVIDER (vosk | deepgram | speechmatics).

import { streamingConfig } from "./config";
import { createTranscriber } from "./ai/registry";
import type { Transcriber } from "./ai/brain";
import type { MediaStreamHandlers } from "./types";

export function createTranscribeHandlers(): MediaStreamHandlers {
  const { provider, language } = streamingConfig.liveTranscription;
  const sessions = new Map<string, Transcriber>();

  return {
    onStart: async (session) => {
      const callId = session.callId ?? session.id;
      const transcriber = createTranscriber(provider, language);
      sessions.set(session.id, transcriber);
      try {
        await transcriber.start((text) => console.log(`📝 [${callId}] ${text}`));
        console.log(`🎧 Live transcription (${provider}) started [${callId}]`);
      } catch (err) {
        sessions.delete(session.id);
        console.error(`❌ Live transcription (${provider}) failed [${callId}]: ${(err as Error).message}`);
      }
    },
    onAudio: (session, frame) => sessions.get(session.id)?.pushAudio(frame.audio),
    onStop: (session) => {
      const transcriber = sessions.get(session.id);
      sessions.delete(session.id);
      void transcriber?.stop();
    },
    onError: (session, err) =>
      console.error(`❌ Live transcription error [${session?.id ?? "?"}]: ${err.message}`),
  };
}
