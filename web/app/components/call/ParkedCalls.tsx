"use client";

import { useEffect, useState } from "react";
import { ParkingSquare, PhoneIncoming } from "lucide-react";
import { Button } from "@/components/ui/button";
import { goApi, type GoParkedCall } from "../../lib/go-api";

const POLL_MS = 10_000;

function waited(since: number): string {
  const secs = Math.max(0, Math.floor(Date.now() / 1000 - since));
  return secs < 60 ? `${secs}s` : `${Math.floor(secs / 60)}m`;
}

/** Calls waiting in the park lot; picking one up dials its slot. */
export function ParkedCalls({ active, onPickUp }: { active: boolean; onPickUp: (slot: string) => void }) {
  const [calls, setCalls] = useState<GoParkedCall[]>([]);

  useEffect(() => {
    if (!active) return;
    let live = true;
    const load = () => {
      if (document.visibilityState !== "visible") return;
      goApi.park
        .list()
        .then((c) => live && setCalls(c ?? []))
        .catch(() => {});
    };
    load();
    const id = window.setInterval(load, POLL_MS);
    return () => {
      live = false;
      window.clearInterval(id);
    };
  }, [active]);

  if (calls.length === 0) return null;
  return (
    <div className="w-full max-w-xs space-y-1.5 rounded-xl border border-border/60 bg-card/75 p-3 shadow">
      <p className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
        <ParkingSquare className="h-3.5 w-3.5" /> Parked calls
      </p>
      {calls.map((c) => (
        <div key={c.slot} className="flex items-center gap-2 text-sm">
          <span className="font-mono font-medium">{c.slot}</span>
          <span className="min-w-0 flex-1 truncate">
            {c.name || c.caller}
            <span className="ml-1 text-xs text-muted-foreground">
              · {waited(c.since)} · by {c.parker}
            </span>
          </span>
          <Button size="sm" variant="outline" onClick={() => onPickUp(c.slot)}>
            <PhoneIncoming className="h-3.5 w-3.5" /> Pick up
          </Button>
        </div>
      ))}
    </div>
  );
}
