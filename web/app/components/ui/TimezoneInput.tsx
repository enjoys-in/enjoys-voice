"use client";

import { useEffect, useId, useMemo, useState } from "react";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";

function listTimezones(): string[] {
  try {
    return Intl.supportedValuesOf("timeZone");
  } catch {
    return ["UTC"];
  }
}

function localTimeIn(timeZone: string): string | null {
  try {
    return new Intl.DateTimeFormat(undefined, { timeZone, weekday: "short", hour: "2-digit", minute: "2-digit" }).format(new Date());
  } catch {
    return null;
  }
}

/** IANA timezone field with suggestions, "use mine" and a live local-time preview. */
export function TimezoneInput({
  id,
  value,
  onChange,
  className,
}: {
  id?: string;
  value: string;
  onChange: (timezone: string) => void;
  className?: string;
}) {
  const listId = useId();
  const zones = useMemo(listTimezones, []);
  const [now, setNow] = useState<string | null>(null);

  useEffect(() => {
    const update = () => setNow(localTimeIn(value.trim() || "UTC"));
    update();
    const timer = setInterval(update, 30_000);
    return () => clearInterval(timer);
  }, [value]);

  return (
    <div className={className}>
      <div className="flex items-center gap-1.5">
        <Input id={id} list={listId} className="w-52" value={value} placeholder="UTC" onChange={(e) => onChange(e.target.value)} />
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={() => onChange(Intl.DateTimeFormat().resolvedOptions().timeZone)}
        >
          Use mine
        </Button>
      </div>
      <datalist id={listId}>
        {zones.map((z) => (
          <option key={z} value={z} />
        ))}
      </datalist>
      <p className={`mt-1 text-[11px] ${now ? "text-muted-foreground" : "text-destructive"}`}>
        {now ? `Now there: ${now}` : "Unknown timezone — pick one from the list"}
      </p>
    </div>
  );
}
