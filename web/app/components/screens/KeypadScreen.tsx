"use client";

import { useState, useCallback, useEffect } from "react";
import { Phone, Delete, Users } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { useCallStore, useSettingsStore } from "../../stores";
import { formatDialDisplay } from "../../lib/phone";
import { playDtmfTone, VALID_DTMF_KEYS } from "../../lib/dtmf";
import { TeamsJoinDialog } from "./TeamsJoinDialog";
import { AddParticipantSheet } from "../call/AddParticipantSheet";
import { ParkedCalls } from "../call/ParkedCalls";

interface KeypadScreenProps {
  onCall: (target: string, name?: string) => void;
  onJoinTeams?: (conferenceId: string, dialInNumber?: string) => void;
  /** Start a conference room and invite the chosen contact (more can be added from the call). */
  onStartConference?: (extension: string) => void;
  active?: boolean;
}

const KEYS = [
  ["1", "2", "3"],
  ["4", "5", "6"],
  ["7", "8", "9"],
  ["+", "0", "#"],
];

const SUB_LABELS: Record<string, string> = {
  "2": "ABC", "3": "DEF",
  "4": "GHI", "5": "JKL", "6": "MNO",
  "7": "PQRS", "8": "TUV", "9": "WXYZ",
};

export function KeypadScreen({ onCall, onJoinTeams, onStartConference, active = true }: KeypadScreenProps) {
  const [number, setNumber] = useState("");
  const [pickingConference, setPickingConference] = useState(false);
  const { settings } = useSettingsStore();
  const inCall = useCallStore((s) => !!s.activeCall);

  const handleKey = useCallback(
    (key: string) => {
      if (key === "+") {
        setNumber((prev) => (prev.length === 0 ? "+" : prev));
        return;
      }
      if (settings.dtmfEnabled) playDtmfTone(key);
      setNumber((prev) => prev + key);
    },
    [settings.dtmfEnabled],
  );

  const handleDelete = useCallback(() => setNumber((prev) => prev.slice(0, -1)), []);

  const handleCall = useCallback(() => {
    if (!number.trim()) return;
    onCall(number.trim());
    setNumber("");
  }, [number, onCall]);

  useEffect(() => {
    if (!active) return;
    const handler = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return;
      if (VALID_DTMF_KEYS.has(e.key)) {
        e.preventDefault();
        handleKey(e.key);
      } else if (e.key === "Backspace") {
        e.preventDefault();
        handleDelete();
      } else if (e.key === "Enter" && number.trim()) {
        e.preventDefault();
        handleCall();
      }
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, [active, handleKey, handleDelete, handleCall, number]);

  return (
    <div className="flex h-full flex-col items-center justify-center gap-3 p-4">
      <Card className="w-full max-w-xs border-border/60 bg-card/75 shadow-xl">
        <CardContent className="space-y-6 p-6">
          <div className="min-h-11 rounded-xl border border-border/50 bg-background/70 px-3 py-2.5 text-center">
            <p className="truncate font-mono text-2xl font-light tracking-wider">
              {number ? formatDialDisplay(number) : <span className="text-sm text-muted-foreground/60">Enter extension or number</span>}
            </p>
          </div>

          <div className="grid grid-cols-3 gap-2.5">
            {KEYS.flat().map((key) => (
              <button
                key={key}
                type="button"
                onClick={() => handleKey(key)}
                className="flex h-15 flex-col items-center justify-center rounded-xl border border-border/50 bg-muted/40 transition-all hover:border-primary/40 hover:bg-muted active:scale-95"
              >
                <span className="text-lg font-medium">{key}</span>
                {SUB_LABELS[key] && (
                  <span className="text-[9px] tracking-widest text-muted-foreground">{SUB_LABELS[key]}</span>
                )}
              </button>
            ))}
          </div>

          <div className="flex items-center justify-center gap-5">
            {onJoinTeams ? <TeamsJoinDialog onJoin={onJoinTeams} /> : <div className="w-12" />}
            <Button
              size="lg"
              className="h-14 w-14 rounded-full bg-success text-white shadow-lg shadow-success/25 hover:bg-success/90"
              onClick={handleCall}
              disabled={!number.trim()}
            >
              <Phone className="h-5 w-5" />
            </Button>
            <Button size="icon" variant="ghost" className="h-12 w-12 rounded-full" onClick={handleDelete} disabled={!number}>
              <Delete className="h-5 w-5" />
            </Button>
          </div>

          {onStartConference && (
            <Button
              variant="outline"
              className="w-full gap-2 rounded-xl"
              onClick={() => setPickingConference(true)}
              disabled={inCall}
            >
              <Users className="h-4 w-4" /> New conference
            </Button>
          )}
        </CardContent>
      </Card>
      <ParkedCalls active={active} onPickUp={(slot) => onCall(slot, `Park ${slot}`)} />

      {onStartConference && (
        <AddParticipantSheet
          open={pickingConference}
          onClose={() => setPickingConference(false)}
          exclude={[]}
          title="Start a conference with"
          onPick={onStartConference}
        />
      )}
    </div>
  );
}
