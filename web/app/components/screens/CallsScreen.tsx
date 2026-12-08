"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Phone, PhoneIncoming, PhoneOutgoing, PhoneMissed, PhoneOff, Voicemail, RefreshCw, Trash2, ChevronRight, Disc } from "lucide-react";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { Button } from "@/components/ui/button";
import { EmptyState } from "../ui/EmptyState";
import { ListScreenSkeleton } from "./ScreenSkeletons";
import { useCallHistory } from "../../hooks/useCallHistory";
import { useAuthStore, useContactStore } from "../../stores";
import { formatPhone } from "../../lib/phone";
import { goApi, type GoRecording } from "../../lib/go-api";
import { CallRecordStatus, type CallRecord } from "../../types";

interface CallsScreenProps {
  onCall: (target: string, name?: string) => void;
}

export function CallsScreen({ onCall }: CallsScreenProps) {
  const { calls, loading, refresh, clearHistory } = useCallHistory();
  const { user } = useAuthStore();
  const myExt = user?.extension;
  // Subscribe to the contact directory so Recents shows saved names instead of
  // raw numbers, and re-renders when contacts load/update. Seed it once (no-op
  // if WS presence already populated it); we never auto-refetch here.
  const contacts = useContactStore((s) => s.contacts);
  const findContact = useContactStore((s) => s.findContact);
  const fetchContacts = useContactStore((s) => s.fetchContacts);
  const [pulling, setPulling] = useState(false);
  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const scrollRef = useRef<HTMLDivElement>(null);
  const startY = useRef(0);
  // Call recordings, indexed by call id, plus the currently-playing one.
  const [recordings, setRecordings] = useState<Map<string, GoRecording>>(new Map());
  const [playing, setPlaying] = useState<{ id: number; url: string } | null>(null);
  const audioRef = useRef<HTMLAudioElement | null>(null);

  useEffect(() => {
    let cancelled = false;
    goApi.recordings
      .list()
      .then((recs) => { if (!cancelled) setRecordings(new Map(recs.map((r) => [r.call_id, r]))); })
      .catch(() => { /* recordings are optional */ });
    return () => { cancelled = true; };
  }, []);

  // Revoke the blob URL when the playback target changes or on unmount.
  useEffect(() => () => { if (playing) URL.revokeObjectURL(playing.url); }, [playing]);

  const togglePlay = useCallback(async (rec: GoRecording) => {
    if (playing?.id === rec.id) {
      audioRef.current?.pause();
      URL.revokeObjectURL(playing.url);
      setPlaying(null);
      return;
    }
    try {
      const url = await goApi.recordings.audioBlobUrl(rec.id);
      setPlaying((prev) => { if (prev) URL.revokeObjectURL(prev.url); return { id: rec.id, url }; });
    } catch { /* ignore playback errors */ }
  }, [playing]);

  useEffect(() => {
    void fetchContacts();
  }, [fetchContacts]);

  // Pull-to-refresh handlers
  const handleTouchStart = useCallback((e: React.TouchEvent) => {
    startY.current = e.touches[0].clientY;
  }, []);

  const handleTouchEnd = useCallback(async (e: React.TouchEvent) => {
    const diff = e.changedTouches[0].clientY - startY.current;
    if (diff > 80 && scrollRef.current?.scrollTop === 0) {
      setPulling(true);
      await refresh();
      setPulling(false);
    }
  }, [refresh]);

  const formatTime = (iso: string) => {
    const d = new Date(iso);
    const now = new Date();
    if (d.toDateString() === now.toDateString()) {
      return d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit", hour12: true });
    }
    return d.toLocaleDateString([], { month: "short", day: "numeric" });
  };

  const formatDuration = (seconds?: number) => {
    if (!seconds) return "";
    const m = Math.floor(seconds / 60);
    const s = seconds % 60;
    return `${m}:${s.toString().padStart(2, "0")}`;
  };

  // Direction relative to the logged-in user: a call I placed is "outbound",
  // regardless of how the server stored it globally.
  const isOutbound = useCallback(
    (call: CallRecord) => !!myExt && call.from === myExt,
    [myExt],
  );

  // The OTHER party (never yourself).
  const peerOf = useCallback(
    (call: CallRecord) => (isOutbound(call) ? call.to : call.from),
    [isOutbound],
  );
  // Prefer a saved contact's name; otherwise fall back to the server-provided
  // caller name (inbound only) and finally the raw number. `contacts` is in the
  // deps so labels refresh once the directory loads.
  const peerLabelOf = useCallback(
    (call: CallRecord) => {
      const peer = isOutbound(call) ? call.to : call.from;
      const contact = findContact(peer);
      if (contact?.name) return contact.name;
      return isOutbound(call) ? call.to : call.fromName || call.from;
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [isOutbound, findContact, contacts],
  );

  const getCallIcon = (call: CallRecord) => {
    if (call.status === CallRecordStatus.Voicemail) return <Voicemail className="h-4 w-4 text-warning" />;
    if (call.status === CallRecordStatus.Unreachable) return <PhoneOff className="h-4 w-4 text-destructive" />;
    if (call.status === CallRecordStatus.Missed) return <PhoneMissed className="h-4 w-4 text-destructive" />;
    if (call.status === CallRecordStatus.Declined) return <PhoneMissed className="h-4 w-4 text-warning" />;
    if (isOutbound(call)) return <PhoneOutgoing className="h-4 w-4 text-success" />;
    return <PhoneIncoming className="h-4 w-4 text-blue-500" />;
  };

  const dateLabel = (iso: string) => {
    const d = new Date(iso);
    const now = new Date();
    const yest = new Date(now);
    yest.setDate(now.getDate() - 1);
    if (d.toDateString() === now.toDateString()) return "Today";
    if (d.toDateString() === yest.toDateString()) return "Yesterday";
    return d.toLocaleDateString([], { weekday: "short", month: "short", day: "numeric" });
  };

  // Build: [ { label: "Today", rows: [ { key, peer, peerLabel, calls[] } ] } ]
  // Consecutive calls (same date + same peer) are merged into one row with a count.
  const groups = useMemo(() => {
    const out: {
      label: string;
      rows: { key: string; peer: string; peerLabel: string; calls: CallRecord[] }[];
    }[] = [];
    let curLabel = "";
    for (const call of calls) {
      const label = dateLabel(call.startTime);
      if (label !== curLabel) {
        out.push({ label, rows: [] });
        curLabel = label;
      }
      const section = out[out.length - 1];
      const peer = peerOf(call);
      const last = section.rows[section.rows.length - 1];
      if (last && last.peer === peer) {
        last.calls.push(call);
      } else {
        section.rows.push({ key: `${label}:${peer}:${call.id}`, peer, peerLabel: peerLabelOf(call), calls: [call] });
      }
    }
    return out;
  }, [calls, peerOf, peerLabelOf]);

  const toggleExpand = (key: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };


  return (
    <div className="flex h-full w-full flex-col p-4 sm:p-6">
      {/* Header */}
      <div className="pb-4 flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold tracking-tight sm:text-2xl">Call History</h1>
          <p className="text-xs text-muted-foreground">Recent inbound, outbound, and missed calls.</p>
        </div>
        <div className="flex gap-1">
          {calls.length > 0 && (
            <Button
              size="icon"
              variant="ghost"
              className="h-8 w-8 text-destructive hover:text-destructive"
              onClick={clearHistory}
              title="Clear recents"
            >
              <Trash2 className="h-4 w-4" />
            </Button>
          )}
          <Button
            size="icon"
            variant="ghost"
            className="h-8 w-8"
            onClick={refresh}
            disabled={loading || pulling}
          >
            <RefreshCw className={`h-4 w-4 ${loading || pulling ? "animate-spin" : ""}`} />
          </Button>
        </div>
      </div>

      {/* Pull indicator */}
      {pulling && (
        <div className="flex justify-center py-2">
          <RefreshCw className="h-4 w-4 animate-spin text-muted-foreground" />
        </div>
      )}

      {/* Call list */}
      <ScrollArea className="flex-1" ref={scrollRef}>
        <div
          className="space-y-1"
          onTouchStart={handleTouchStart}
          onTouchEnd={handleTouchEnd}
        >
          {calls.length === 0 && loading ? (
            <ListScreenSkeleton rows={6} />
          ) : calls.length === 0 && !loading ? (
            <EmptyState
              icon={<Phone className="h-12 w-12" />}
              title="No recent calls"
              description="Your call history will appear here"
            />
          ) : (
            groups.map((section) => (
              <div key={section.label} className="mb-3">
                <h2 className="px-1 py-1.5 text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                  {section.label}
                </h2>
                {section.rows.map((row) => {
                  const latest = row.calls[0];
                  const count = row.calls.length;
                  const isOpen = expanded.has(row.key);
                  return (
                    <div key={row.key}>
                      <div className="flex items-center gap-3 p-3 rounded-xl hover:bg-accent/50 transition-colors group">
                        <Avatar className="h-10 w-10">
                          <AvatarFallback className="text-xs bg-muted">
                            {row.peerLabel.slice(0, 2).toUpperCase()}
                          </AvatarFallback>
                        </Avatar>
                        <button
                          type="button"
                          className="flex-1 min-w-0 text-left"
                          onClick={() => count > 1 && toggleExpand(row.key)}
                        >
                          <div className="flex items-center gap-2">
                            {getCallIcon(latest)}
                            <span className={`text-sm font-medium truncate ${latest.status === CallRecordStatus.Missed || latest.status === CallRecordStatus.Unreachable ? "text-destructive" : ""}`}>
                              {formatPhone(row.peerLabel)}
                            </span>
                            {count > 1 && (
                              <span className="text-xs text-muted-foreground">({count})</span>
                            )}
                          </div>
                          <p className="text-xs text-muted-foreground mt-0.5">
                            {formatPhone(row.peer)}
                            {latest.duration ? ` · ${formatDuration(latest.duration)}` : ""}
                            {latest.cost && latest.cost > 0
                              ? ` · ${latest.cost.toFixed(4)}${latest.currency ? ` ${latest.currency}` : ""}`
                              : ""}
                          </p>
                        </button>
                        <div className="flex items-center gap-2">
                          <span className="text-xs text-muted-foreground">{formatTime(latest.startTime)}</span>
                          {count > 1 && (
                            <ChevronRight
                              className={`h-4 w-4 text-muted-foreground transition-transform ${isOpen ? "rotate-90" : ""}`}
                              onClick={() => toggleExpand(row.key)}
                            />
                          )}
                          {recordings.has(latest.id) && (
                            <button
                              type="button"
                              onClick={() => togglePlay(recordings.get(latest.id)!)}
                              className="text-primary hover:opacity-80"
                              aria-label="Play recording"
                              title="Play recording"
                            >
                              <Disc className={`h-4 w-4 ${playing?.id === recordings.get(latest.id)!.id ? "animate-pulse" : ""}`} />
                            </button>
                          )}
                          <Button
                            size="icon"
                            variant="ghost"
                            className="h-8 w-8 opacity-0 group-hover:opacity-100 transition-opacity"
                            onClick={() => onCall(row.peer, row.peerLabel)}
                          >
                            <Phone className="h-4 w-4 text-success" />
                          </Button>
                        </div>
                      </div>

                      {/* Inline recording player (single-call groups play here). */}
                      {!isOpen && recordings.has(latest.id) && playing?.id === recordings.get(latest.id)!.id && (
                        <audio ref={audioRef} src={playing.url} autoPlay controls
                          className="w-full h-8 mb-1 ml-12" onEnded={() => setPlaying(null)} />
                      )}

                      {/* Expanded per-call history for this number */}
                      {isOpen && count > 1 && (
                        <div className="ml-12 pl-2 border-l border-border/60 space-y-1 mb-1">
                          {row.calls.map((c) => {
                            const rec = recordings.get(c.id);
                            return (
                            <div key={c.id}>
                              <div className="flex items-center gap-2 py-1.5 text-xs">
                              {getCallIcon(c)}
                              <span className={`capitalize ${c.status === CallRecordStatus.Missed || c.status === CallRecordStatus.Unreachable ? "text-destructive" : "text-muted-foreground"}`}>
                                {c.status}
                              </span>
                              <span className="text-muted-foreground/70">
                                {c.duration ? formatDuration(c.duration) : ""}
                              </span>
                              {c.cost && c.cost > 0 && (
                                <span className="text-muted-foreground/70">
                                  {c.cost.toFixed(4)}{c.currency ? ` ${c.currency}` : ""}
                                </span>
                              )}
                              <span className="ml-auto text-muted-foreground">{formatTime(c.startTime)}</span>
                              {rec && (
                                <button
                                  type="button"
                                  onClick={() => togglePlay(rec)}
                                  className="text-primary hover:opacity-80"
                                  aria-label="Play recording"
                                  title="Play recording"
                                >
                                  <Disc className={`h-3.5 w-3.5 ${playing?.id === rec.id ? "animate-pulse" : ""}`} />
                                </button>
                              )}
                              </div>
                              {rec && playing?.id === rec.id && (
                                <audio ref={audioRef} src={playing.url} autoPlay controls
                                  className="w-full h-8 mb-1" onEnded={() => setPlaying(null)} />
                              )}
                            </div>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            ))
          )}
        </div>
      </ScrollArea>
    </div>
  );
}
