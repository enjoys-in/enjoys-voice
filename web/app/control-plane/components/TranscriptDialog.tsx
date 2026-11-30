"use client";

import { useEffect, useMemo, useState } from "react";
import { Bot, User } from "lucide-react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { ScrollArea } from "@/components/ui/scroll-area";
import { cn } from "@/lib/utils";
import { goApi } from "../../lib/go-api";
import { useLiveTranscript } from "../../hooks/useLiveTranscript";

type Line = { key: string; speaker: "caller" | "agent"; text: string; at: string };

/** Stored transcript for a call, extended live while the call is in progress. */
export function TranscriptDialog({ callId, onClose }: { callId: string | null; onClose: () => void }) {
  const [history, setHistory] = useState<Line[]>([]);
  const [state, setState] = useState<"loading" | "ready" | "error">("loading");
  const live = useLiveTranscript(callId);

  useEffect(() => {
    if (!callId) return;
    setState("loading");
    goApi
      .getTranscript(callId)
      .then((rows) => {
        setHistory(rows.map((r) => ({ key: `h${r.id}`, speaker: r.speaker, text: r.text, at: r.created_at })));
        setState("ready");
      })
      .catch(() => setState("error"));
  }, [callId]);

  const lines = useMemo(() => {
    const last = history.length ? new Date(history[history.length - 1].at).getTime() : 0;
    const fresh = live
      .filter((l) => new Date(l.createdAt).getTime() > last)
      .map((l, i) => ({ key: `l${i}`, speaker: l.speaker, text: l.text, at: l.createdAt }));
    return [...history, ...fresh];
  }, [history, live]);

  return (
    <Dialog open={!!callId} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Call transcript</DialogTitle>
          <DialogDescription className="truncate font-mono text-xs">{callId}</DialogDescription>
        </DialogHeader>

        <ScrollArea className="max-h-[60vh] pr-2">
          {state === "loading" && <p className="py-6 text-center text-sm text-muted-foreground">Loading…</p>}
          {state === "error" && (
            <p className="py-6 text-center text-sm text-destructive">Couldn&apos;t load this transcript.</p>
          )}
          {state === "ready" && lines.length === 0 && (
            <p className="py-6 text-center text-sm text-muted-foreground">
              No transcript for this call. Live transcription runs on IVR calls in transcribe or AI-agent mode.
            </p>
          )}
          <div className="space-y-2">
            {lines.map((l) => (
              <div key={l.key} className={cn("flex gap-2", l.speaker === "agent" && "flex-row-reverse")}>
                <span className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-muted">
                  {l.speaker === "agent" ? <Bot className="h-3.5 w-3.5" /> : <User className="h-3.5 w-3.5" />}
                </span>
                <div
                  className={cn(
                    "max-w-[80%] rounded-lg px-3 py-1.5 text-sm",
                    l.speaker === "agent" ? "bg-primary/10" : "bg-muted/60",
                  )}
                >
                  <p>{l.text}</p>
                  <p className="mt-0.5 text-[10px] text-muted-foreground">{new Date(l.at).toLocaleTimeString()}</p>
                </div>
              </div>
            ))}
          </div>
        </ScrollArea>
      </DialogContent>
    </Dialog>
  );
}
