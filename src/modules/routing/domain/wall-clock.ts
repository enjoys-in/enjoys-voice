export interface WallClock {
  /** 0 = Sunday … 6 = Saturday */
  dayOfWeek: number;
  /** Minutes since local midnight. */
  minute: number;
  /** Local calendar date, YYYY-MM-DD. */
  date: string;
}

const WEEKDAYS: Record<string, number> = { Sun: 0, Mon: 1, Tue: 2, Wed: 3, Thu: 4, Fri: 5, Sat: 6 };
const formatters = new Map<string, Intl.DateTimeFormat | null>();

/** The wall-clock time `now` shows in `timeZone` (IANA name); server local time when unset or unknown. */
export function wallClock(now: Date, timeZone?: string): WallClock {
  const fmt = timeZone ? formatterFor(timeZone) : null;
  if (!fmt) return localClock(now);

  const parts: Record<string, string> = {};
  for (const p of fmt.formatToParts(now)) parts[p.type] = p.value;
  return {
    dayOfWeek: WEEKDAYS[parts.weekday] ?? now.getDay(),
    minute: (Number(parts.hour) % 24) * 60 + Number(parts.minute),
    date: `${parts.year}-${parts.month}-${parts.day}`,
  };
}

function formatterFor(timeZone: string): Intl.DateTimeFormat | null {
  if (!formatters.has(timeZone)) {
    try {
      formatters.set(timeZone, new Intl.DateTimeFormat('en-US', {
        timeZone,
        hourCycle: 'h23',
        weekday: 'short',
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
      }));
    } catch {
      console.warn(`⚠️ Unknown timezone "${timeZone}" — using server local time`);
      formatters.set(timeZone, null);
    }
  }
  return formatters.get(timeZone) ?? null;
}

function localClock(now: Date): WallClock {
  const pad = (n: number) => String(n).padStart(2, '0');
  return {
    dayOfWeek: now.getDay(),
    minute: now.getHours() * 60 + now.getMinutes(),
    date: `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`,
  };
}
