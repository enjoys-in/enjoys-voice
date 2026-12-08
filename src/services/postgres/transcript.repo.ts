import { getPool } from './pool';

/** Append one utterance to `call_transcripts` (table owned by the Go API's AutoMigrate). */
export async function insertTranscriptLine(callId: string, speaker: string, text: string): Promise<void> {
  await getPool().query(
    `INSERT INTO call_transcripts (call_id, speaker, text, created_at) VALUES ($1, $2, $3, NOW())`,
    [callId, speaker, text],
  );
}
