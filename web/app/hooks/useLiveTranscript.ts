"use client";

import { useEffect, useState } from "react";
import { getSignalingUrl } from "../lib/runtime-config";

export interface LiveTranscriptLine {
  callId: string;
  speaker: "caller" | "agent";
  text: string;
  createdAt: string;
}

/**
 * Streams new transcript lines for one call over the signaling WebSocket while
 * `callId` is set. The server only accepts admins and the call's participants.
 */
export function useLiveTranscript(callId: string | null): LiveTranscriptLine[] {
  const [lines, setLines] = useState<LiveTranscriptLine[]>([]);

  useEffect(() => {
    setLines([]);
    const url = getSignalingUrl();
    if (!callId || !url) return;

    let ws: WebSocket;
    try {
      ws = new WebSocket(url);
    } catch {
      return;
    }
    ws.onopen = () => ws.send(JSON.stringify({ type: "subscribe_transcript", callId }));
    ws.onmessage = (e) => {
      try {
        const msg = JSON.parse(e.data);
        if (msg?.type === "transcript_line" && msg.line?.callId === callId) {
          setLines((prev) => [...prev, msg.line as LiveTranscriptLine]);
        }
      } catch {
        /* ignore non-JSON frames */
      }
    };
    return () => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: "unsubscribe_transcript", callId }));
      ws.close();
    };
  }, [callId]);

  return lines;
}
