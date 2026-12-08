"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Presentation,
  Plus,
  Pencil,
  Trash2,
  Save,
  Loader2,
  Mic,
  MicOff,
  Volume2,
  VolumeX,
  UserMinus,
  Lock,
  Unlock,
  Circle,
  Square,
  PhoneOff,
  PhoneOutgoing,
  Play,
  Download,
  CalendarClock,
  Disc,
  Crown,
} from "lucide-react";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  ConfirmDialog,
  FormField,
  InfoBanner,
  PageHeader,
  SectionCard,
  SegmentedTabs,
  StatusBadge,
  TableSkeleton,
  ToggleRow,
} from "../../components/ui/saas-kit";
import { EmptyState } from "../../components/ui/EmptyState";
import {
  goApi,
  type GoConfAction,
  type GoConfMember,
  type GoConfRecording,
  type GoLiveConference,
  type GoScheduledConference,
  type GoScheduledConferenceInput,
  type UserResponse,
} from "../../lib/go-api";

type View = "live" | "scheduled" | "recordings";

const EXT_RE = /^\d{4,7}$/;
const PIN_RE = /^\d{4,6}$/;
const DIAL_RE = /^\+?\d{7,15}$/;
const POLL_MS = 5000;

const OPTION_HINTS = {
  announce: "Callers record their name; it is played to the room when they join or leave.",
  waitHost: "Members hear hold music until the host joins.",
  quiet: "No join/leave tones.",
};

function errMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

function fmtDateTime(v: string | number | null | undefined): string {
  if (v === null || v === undefined || v === "") return "—";
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
}

function fmtSince(ms: number | undefined, now: number): string {
  if (!ms) return "";
  const secs = Math.max(0, Math.floor((now - ms) / 1000));
  const h = Math.floor(secs / 3600);
  const m = Math.floor((secs % 3600) / 60);
  const s = secs % 60;
  return h > 0 ? `${h}h ${m}m` : `${m}:${String(s).padStart(2, "0")}`;
}

function toLocalInput(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function localInputToIso(v: string): string {
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? "" : d.toISOString();
}

export function ConferencesTab({ users = [] }: { users?: UserResponse[] }) {
  const [view, setView] = useState<View>("live");

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Presentation}
        title="Conferences"
        description="Monitor and control live conference rooms, book rooms ahead of time, and manage recordings."
        actions={
          <SegmentedTabs<View>
            value={view}
            onChange={setView}
            options={[
              { value: "live", label: "Live" },
              { value: "scheduled", label: "Scheduled" },
              { value: "recordings", label: "Recordings" },
            ]}
          />
        }
      />
      {view === "live" && <LiveView />}
      {view === "scheduled" && <ScheduledView users={users} />}
      {view === "recordings" && <RecordingsView />}
    </div>
  );
}

// ─── Live ─────────────────────────────────────────────────

function LiveView() {
  const [rooms, setRooms] = useState<GoLiveConference[] | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const [actionErr, setActionErr] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [toEnd, setToEnd] = useState<GoLiveConference | null>(null);
  const [now, setNow] = useState(() => Date.now());

  const load = useCallback(async () => {
    try {
      const list = await goApi.conferences.live();
      setRooms(list ?? []);
      setLoadErr("");
    } catch (err) {
      setLoadErr(errMessage(err, "Couldn't load live conferences."));
    }
    setNow(Date.now());
  }, []);

  useEffect(() => {
    void load();
    const id = window.setInterval(() => {
      if (document.visibilityState === "visible") void load();
    }, POLL_MS);
    const onVisible = () => {
      if (document.visibilityState === "visible") void load();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.clearInterval(id);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [load]);

  const control = async (room: string, action: GoConfAction, extra: { member?: string; number?: string } = {}) => {
    const key = `${room}:${action}:${extra.member ?? extra.number ?? ""}`;
    setBusy(key);
    setActionErr("");
    try {
      await goApi.conferences.control(room, { action, ...extra });
      await load();
      return true;
    } catch (err) {
      setActionErr(errMessage(err, "The conference command failed."));
      if (err && typeof err === "object" && "status" in err && (err as { status: number }).status === 404) {
        await load();
      }
      return false;
    } finally {
      setBusy(null);
    }
  };

  const handleEnd = async () => {
    if (!toEnd) return;
    const room = toEnd.id;
    await control(room, "end");
    setToEnd(null);
  };

  if (loadErr && rooms === null) {
    return <InfoBanner tone="danger">{loadErr}</InfoBanner>;
  }

  return (
    <div className="space-y-4">
      {actionErr && <InfoBanner tone="danger">{actionErr}</InfoBanner>}
      {loadErr && rooms !== null && <InfoBanner tone="warning">{loadErr}</InfoBanner>}

      {rooms === null ? (
        <div className="space-y-2">
          <Skeleton className="h-32 w-full rounded-xl" />
          <Skeleton className="h-32 w-full rounded-xl" />
        </div>
      ) : rooms.length === 0 ? (
        <EmptyState
          icon={<Presentation className="h-5 w-5" />}
          title="No live conferences"
          description="Rooms appear here while someone is in them. Extensions dial conf<room>; phone callers use the IVR conference node with the PIN."
        />
      ) : (
        <div className="grid gap-3">
          {rooms.map((r) => (
            <LiveRoomCard
              key={r.id}
              room={r}
              now={now}
              busy={busy}
              onControl={control}
              onEnd={() => setToEnd(r)}
            />
          ))}
        </div>
      )}

      <ConfirmDialog
        open={!!toEnd}
        title={`End "${toEnd?.name || toEnd?.id || ""}"?`}
        description="Everyone in the room is disconnected and any recording stops."
        confirmLabel="End conference"
        busy={!!toEnd && busy === `${toEnd.id}:end:`}
        onCancel={() => setToEnd(null)}
        onConfirm={() => void handleEnd()}
      />
    </div>
  );
}

function LiveRoomCard({
  room,
  now,
  busy,
  onControl,
  onEnd,
}: {
  room: GoLiveConference;
  now: number;
  busy: string | null;
  onControl: (room: string, action: GoConfAction, extra?: { member?: string; number?: string }) => Promise<boolean>;
  onEnd: () => void;
}) {
  const [dialNumber, setDialNumber] = useState("");
  const dial = dialNumber.trim();
  const dialErr = dial && !DIAL_RE.test(dial) ? "7-15 digits, optional leading +" : undefined;
  const isBusy = (action: GoConfAction, target = "") => busy === `${room.id}:${action}:${target}`;
  const members = room.members ?? [];
  const joined = members.filter((m) => m.state === "joined").length;
  const opts = room.options;

  const handleDial = async () => {
    if (!dial || dialErr) return;
    if (await onControl(room.id, "dial", { number: dial })) setDialNumber("");
  };

  return (
    <Card className="border-border/60 bg-card/70">
      <CardContent className="space-y-3 p-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <Presentation className="h-4 w-4 shrink-0 text-primary" />
              <span className="truncate font-semibold">{room.name || `Room ${room.id}`}</span>
              <span className="font-mono text-xs text-muted-foreground">{room.id}</span>
              {room.locked && <StatusBadge label="Locked" tone="warning" />}
              {room.recording && <StatusBadge label="Recording" tone="danger" dot />}
              {room.scheduled && <StatusBadge label="Scheduled" tone="info" />}
            </div>
            <p className="mt-1 text-xs text-muted-foreground">
              {room.pin ? <>PIN <span className="font-mono">{room.pin}</span> · </> : "No PIN · "}
              Host {room.host || "—"} · {joined} joined
              {opts?.maxMembers ? ` / ${opts.maxMembers} max` : ""} · up {fmtSince(room.createdAt, now)}
              {opts?.announce ? " · name announce" : ""}
              {opts?.waitHost ? " · waits for host" : ""}
              {opts?.quiet ? " · quiet" : ""}
            </p>
          </div>
          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
            <Button
              variant="outline"
              size="sm"
              disabled={isBusy(room.locked ? "unlock" : "lock")}
              onClick={() => void onControl(room.id, room.locked ? "unlock" : "lock")}
            >
              {room.locked ? <Unlock className="h-3.5 w-3.5" /> : <Lock className="h-3.5 w-3.5" />}
              {room.locked ? "Unlock" : "Lock"}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={isBusy(room.recording ? "record_stop" : "record_start")}
              onClick={() => void onControl(room.id, room.recording ? "record_stop" : "record_start")}
            >
              {room.recording ? <Square className="h-3.5 w-3.5" /> : <Circle className="h-3.5 w-3.5" />}
              {room.recording ? "Stop recording" : "Record"}
            </Button>
            <Button variant="destructive" size="sm" onClick={onEnd}>
              <PhoneOff className="h-3.5 w-3.5" /> End
            </Button>
          </div>
        </div>

        <div className="overflow-x-auto rounded-lg border border-border/50">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-border/50 text-xs text-muted-foreground">
                <th className="px-3 py-2 text-left font-medium">Member</th>
                <th className="px-3 py-2 text-left font-medium">State</th>
                <th className="px-3 py-2 text-left font-medium">In room</th>
                <th className="px-3 py-2 text-right font-medium">Controls</th>
              </tr>
            </thead>
            <tbody>
              {members.length === 0 ? (
                <tr>
                  <td colSpan={4} className="px-3 py-4 text-center text-xs text-muted-foreground">
                    Nobody in the room.
                  </td>
                </tr>
              ) : (
                members.map((m) => (
                  <MemberRow key={`${m.extension}:${m.memberId ?? ""}`} room={room.id} member={m} now={now} isBusy={isBusy} onControl={onControl} />
                ))
              )}
            </tbody>
          </table>
        </div>

        <div className="flex flex-wrap items-start gap-2">
          <div className="max-w-60 flex-1">
            <Input
              value={dialNumber}
              placeholder="Call a phone number"
              inputMode="tel"
              className="h-8 font-mono text-sm"
              onChange={(e) => setDialNumber(e.target.value.replace(/[^\d+]/g, ""))}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  void handleDial();
                }
              }}
            />
            {dialErr && <p className="mt-1 text-[11px] text-destructive">{dialErr}</p>}
          </div>
          <Button variant="outline" size="sm" disabled={!dial || !!dialErr || isBusy("dial", dial)} onClick={() => void handleDial()}>
            {isBusy("dial", dial) ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <PhoneOutgoing className="h-3.5 w-3.5" />}
            Call into room
          </Button>
          <p className="basis-full text-[11px] text-muted-foreground">
            Placed through the PSTN trunk and billed to your account.
          </p>
        </div>
      </CardContent>
    </Card>
  );
}

function MemberRow({
  room,
  member: m,
  now,
  isBusy,
  onControl,
}: {
  room: string;
  member: GoConfMember;
  now: number;
  isBusy: (action: GoConfAction, target?: string) => boolean;
  onControl: (room: string, action: GoConfAction, extra?: { member?: string; number?: string }) => Promise<boolean>;
}) {
  const joined = m.state === "joined";
  const stateTone = joined ? "success" : m.state === "ringing" ? "warning" : "neutral";
  const muteAction: GoConfAction = m.muted ? "unmute" : "mute";
  const deafAction: GoConfAction = m.deaf ? "undeaf" : "deaf";

  return (
    <tr className="border-b border-border/30 last:border-0 hover:bg-accent/30">
      <td className="px-3 py-2">
        <div className="flex items-center gap-1.5">
          {m.isHost && <Crown className="h-3.5 w-3.5 text-amber-500" aria-label="Host" />}
          <span className="font-medium">{m.name || m.extension}</span>
        </div>
        {m.name && <div className="font-mono text-[11px] text-muted-foreground">{m.extension}</div>}
      </td>
      <td className="px-3 py-2">
        <div className="flex flex-wrap items-center gap-1">
          <StatusBadge label={m.state} tone={stateTone} dot={joined} />
          {m.muted && <StatusBadge label="Muted" tone="neutral" />}
          {m.deaf && <StatusBadge label="Deaf" tone="neutral" />}
        </div>
      </td>
      <td className="px-3 py-2 tabular-nums text-muted-foreground">{joined ? fmtSince(m.joinedAt, now) : "—"}</td>
      <td className="px-3 py-2">
        <div className="flex justify-end gap-0.5">
          <Button
            variant="ghost"
            size="icon-sm"
            disabled={!joined || isBusy(muteAction, m.extension)}
            onClick={() => void onControl(room, muteAction, { member: m.extension })}
            aria-label={m.muted ? "Unmute" : "Mute"}
            title={m.muted ? "Unmute" : "Mute"}
          >
            {m.muted ? <MicOff className="h-4 w-4" /> : <Mic className="h-4 w-4" />}
          </Button>
          <Button
            variant="ghost"
            size="icon-sm"
            disabled={!joined || isBusy(deafAction, m.extension)}
            onClick={() => void onControl(room, deafAction, { member: m.extension })}
            aria-label={m.deaf ? "Undeafen" : "Deafen"}
            title={m.deaf ? "Undeafen" : "Deafen"}
          >
            {m.deaf ? <VolumeX className="h-4 w-4" /> : <Volume2 className="h-4 w-4" />}
          </Button>
          <Button
            variant="ghost"
            size="icon-sm"
            className="text-muted-foreground hover:text-destructive"
            disabled={isBusy("kick", m.extension)}
            onClick={() => void onControl(room, "kick", { member: m.extension })}
            aria-label="Remove from room"
            title="Remove from room"
          >
            <UserMinus className="h-4 w-4" />
          </Button>
        </div>
      </td>
    </tr>
  );
}

// ─── Scheduled ────────────────────────────────────────────

function ScheduledView({ users }: { users: UserResponse[] }) {
  const [rows, setRows] = useState<GoScheduledConference[] | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const [actionErr, setActionErr] = useState("");
  const [draft, setDraft] = useState<GoScheduledConference | null>(null);
  const [creating, setCreating] = useState(false);
  const [toDelete, setToDelete] = useState<GoScheduledConference | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = async () => {
    try {
      const list = await goApi.conferences.listScheduled();
      setRows(list ?? []);
      setLoadErr("");
    } catch (err) {
      setLoadErr(errMessage(err, "Couldn't load booked conferences."));
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const openCreate = () => {
    const start = new Date(Date.now() + 60 * 60 * 1000);
    start.setMinutes(0, 0, 0);
    const end = new Date(start.getTime() + 60 * 60 * 1000);
    setCreating(true);
    setDraft({
      id: 0,
      room: "",
      name: "",
      hostExtension: "",
      pin: "",
      invitees: [],
      startsAt: start.toISOString(),
      endsAt: end.toISOString(),
      maxMembers: 0,
      announce: false,
      waitHost: false,
      quiet: false,
      createdBy: "",
      createdAt: "",
      updatedAt: "",
    });
  };

  const handleDelete = async () => {
    if (!toDelete) return;
    setDeleting(true);
    setActionErr("");
    try {
      await goApi.conferences.removeScheduled(toDelete.id);
      setToDelete(null);
      await load();
    } catch (err) {
      setToDelete(null);
      setActionErr(errMessage(err, "Couldn't delete the booking."));
    } finally {
      setDeleting(false);
    }
  };

  const userName = (ext: string) => users.find((u) => u.extension === ext)?.name;

  if (loadErr && rows === null) {
    return <InfoBanner tone="danger">{loadErr}</InfoBanner>;
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-xs text-muted-foreground">
          Booked rooms open 10 minutes before the start. Extensions dial <span className="font-mono">conf&lt;room&gt;</span>; phone callers use the IVR conference node with the PIN.
        </p>
        <Button onClick={openCreate}>
          <Plus className="h-4 w-4" /> Book conference
        </Button>
      </div>

      {actionErr && <InfoBanner tone="danger">{actionErr}</InfoBanner>}

      <SectionCard title="Booked conferences" icon={CalendarClock} flush>
        {rows === null ? (
          <TableSkeleton cols={6} rows={3} />
        ) : rows.length === 0 ? (
          <p className="px-4 py-8 text-center text-sm text-muted-foreground">No conferences booked.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-border/50 text-xs text-muted-foreground">
                  <th className="px-4 py-2 text-left font-medium">Conference</th>
                  <th className="px-3 py-2 text-left font-medium">Dial-in / PIN</th>
                  <th className="px-3 py-2 text-left font-medium">Host</th>
                  <th className="px-3 py-2 text-left font-medium">When</th>
                  <th className="px-3 py-2 text-left font-medium">Invitees</th>
                  <th className="px-3 py-2 text-right font-medium" />
                </tr>
              </thead>
              <tbody>
                {rows.map((s) => {
                  const ended = new Date(s.endsAt).getTime() < Date.now();
                  return (
                    <tr key={s.id} className="border-b border-border/30 last:border-0 hover:bg-accent/30">
                      <td className="px-4 py-2">
                        <div className="flex items-center gap-2">
                          <span className="font-medium">{s.name}</span>
                          {ended && <StatusBadge label="Ended" tone="neutral" />}
                        </div>
                        <div className="text-[11px] text-muted-foreground">
                          {[
                            s.maxMembers ? `max ${s.maxMembers}` : "",
                            s.announce ? "name announce" : "",
                            s.waitHost ? "waits for host" : "",
                            s.quiet ? "quiet" : "",
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                        </div>
                      </td>
                      <td className="px-3 py-2 font-mono">
                        <div>{s.room}</div>
                        <div className="text-[11px] text-muted-foreground">PIN {s.pin || "—"}</div>
                      </td>
                      <td className="px-3 py-2">
                        <div className="font-mono">{s.hostExtension}</div>
                        {userName(s.hostExtension) && (
                          <div className="text-[11px] text-muted-foreground">{userName(s.hostExtension)}</div>
                        )}
                      </td>
                      <td className="px-3 py-2 text-xs">
                        <div>{fmtDateTime(s.startsAt)}</div>
                        <div className="text-muted-foreground">to {fmtDateTime(s.endsAt)}</div>
                      </td>
                      <td className="px-3 py-2 font-mono text-xs">
                        {(s.invitees ?? []).length ? s.invitees.join(", ") : "—"}
                      </td>
                      <td className="px-3 py-2">
                        <div className="flex justify-end gap-0.5">
                          <Button variant="ghost" size="icon-sm" onClick={() => { setCreating(false); setDraft(s); }} aria-label="Edit booking">
                            <Pencil className="h-4 w-4" />
                          </Button>
                          <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-destructive" onClick={() => setToDelete(s)} aria-label="Delete booking">
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </SectionCard>

      <ScheduleDialog
        draft={draft}
        creating={creating}
        users={users}
        onClose={() => setDraft(null)}
        onSaved={async () => {
          setDraft(null);
          await load();
        }}
      />

      <ConfirmDialog
        open={!!toDelete}
        title={`Delete booking "${toDelete?.name ?? ""}"?`}
        description="Its dial-in number and PIN stop working. This can't be undone."
        confirmLabel="Delete booking"
        busy={deleting}
        onCancel={() => setToDelete(null)}
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}

function ScheduleDialog({
  draft,
  creating,
  users,
  onClose,
  onSaved,
}: {
  draft: GoScheduledConference | null;
  creating: boolean;
  users: UserResponse[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [name, setName] = useState("");
  const [host, setHost] = useState("");
  const [pin, setPin] = useState("");
  const [invitees, setInvitees] = useState("");
  const [startsAt, setStartsAt] = useState("");
  const [endsAt, setEndsAt] = useState("");
  const [maxMembers, setMaxMembers] = useState(0);
  const [announce, setAnnounce] = useState(false);
  const [waitHost, setWaitHost] = useState(false);
  const [quiet, setQuiet] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!draft) return;
    setName(draft.name);
    setHost(draft.hostExtension);
    setPin(draft.pin);
    setInvitees((draft.invitees ?? []).join(", "));
    setStartsAt(toLocalInput(draft.startsAt));
    setEndsAt(toLocalInput(draft.endsAt));
    setMaxMembers(draft.maxMembers ?? 0);
    setAnnounce(draft.announce);
    setWaitHost(draft.waitHost);
    setQuiet(draft.quiet);
    setError("");
  }, [draft]);

  const inviteeList = useMemo(
    () => [...new Set(invitees.split(",").map((s) => s.trim()).filter(Boolean))],
    [invitees]
  );
  const badInvitees = inviteeList.filter((x) => !EXT_RE.test(x));

  const startMs = new Date(startsAt).getTime();
  const endMs = new Date(endsAt).getTime();
  const hostErr = host && !EXT_RE.test(host) ? "4-7 digit extension" : undefined;
  const pinErr = pin && !PIN_RE.test(pin) ? "4-6 digits, or blank to generate" : undefined;
  const inviteeErr = badInvitees.length ? `Not extensions: ${badInvitees.join(", ")}` : undefined;
  const timeErr =
    startsAt && endsAt
      ? endMs <= startMs
        ? "End must be after start"
        : endMs - startMs > 24 * 60 * 60 * 1000
          ? "At most 24 hours long"
          : undefined
      : undefined;
  const maxErr = maxMembers < 0 || maxMembers > 100 ? "0-100" : undefined;
  const valid =
    name.trim() !== "" &&
    EXT_RE.test(host) &&
    !pinErr &&
    !inviteeErr &&
    !!startsAt &&
    !!endsAt &&
    !timeErr &&
    !maxErr;

  const handleSave = async () => {
    if (!draft || saving || !valid) return;
    setSaving(true);
    setError("");
    const payload: GoScheduledConferenceInput = {
      name: name.trim(),
      hostExtension: host,
      pin,
      invitees: inviteeList,
      startsAt: localInputToIso(startsAt),
      endsAt: localInputToIso(endsAt),
      maxMembers,
      announce,
      waitHost,
      quiet,
    };
    try {
      if (creating) await goApi.conferences.createScheduled(payload);
      else await goApi.conferences.updateScheduled(draft.id, payload);
      onSaved();
    } catch (err) {
      setError(errMessage(err, "Couldn't save the booking."));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={!!draft} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{creating ? "Book a conference" : `Edit ${draft?.name ?? "booking"}`}</DialogTitle>
          <DialogDescription>
            {creating
              ? "A 6-digit dial-in number is assigned when you save. The room opens 10 minutes before the start."
              : `Dial-in ${draft?.room ?? ""}. The room opens 10 minutes before the start.`}
          </DialogDescription>
        </DialogHeader>

        <div className="grid gap-4 py-1">
          <div className="grid gap-4 sm:grid-cols-2">
            <FormField label="Name">
              <Input value={name} maxLength={80} placeholder="Weekly sync" onChange={(e) => setName(e.target.value)} />
            </FormField>
            <FormField label="Host extension" error={hostErr}>
              <Input
                value={host}
                list="conf-directory"
                inputMode="numeric"
                maxLength={7}
                placeholder="1001"
                className="font-mono"
                onChange={(e) => setHost(e.target.value.replace(/\D/g, ""))}
              />
            </FormField>
            <FormField label="Starts" error={timeErr}>
              <Input type="datetime-local" value={startsAt} onChange={(e) => setStartsAt(e.target.value)} />
            </FormField>
            <FormField label="Ends">
              <Input type="datetime-local" value={endsAt} onChange={(e) => setEndsAt(e.target.value)} />
            </FormField>
            <FormField label="PIN" error={pinErr} hint="Blank = generate one; else 4-6 digits">
              <Input
                value={pin}
                inputMode="numeric"
                maxLength={6}
                placeholder="Auto"
                className="font-mono"
                onChange={(e) => setPin(e.target.value.replace(/\D/g, ""))}
              />
            </FormField>
            <FormField label="Max members" error={maxErr} hint="0 = default cap; up to 100">
              <Input
                type="number"
                value={maxMembers}
                min={0}
                max={100}
                className="text-sm tabular-nums"
                onChange={(e) => setMaxMembers(Number(e.target.value))}
              />
            </FormField>
          </div>

          <FormField label="Invitees" error={inviteeErr} hint="Comma-separated extensions">
            <Input
              value={invitees}
              placeholder="1002, 1003"
              className="font-mono"
              onChange={(e) => setInvitees(e.target.value.replace(/[^\d,\s]/g, ""))}
            />
          </FormField>
          <datalist id="conf-directory">
            {users.map((u) => (
              <option key={u.extension} value={u.extension}>
                {u.name}
              </option>
            ))}
          </datalist>

          <div className="rounded-lg border border-border/50 px-3 py-1.5">
            <ToggleRow label="Announce names" hint={OPTION_HINTS.announce} checked={announce} onChange={setAnnounce} />
            <ToggleRow label="Wait for host" hint={OPTION_HINTS.waitHost} checked={waitHost} onChange={setWaitHost} />
            <ToggleRow label="Quiet mode" hint={OPTION_HINTS.quiet} checked={quiet} onChange={setQuiet} />
          </div>

          {error && <InfoBanner tone="danger">{error}</InfoBanner>}
        </div>

        <DialogFooter>
          <Button variant="ghost" onClick={onClose} disabled={saving}>Cancel</Button>
          <Button onClick={() => void handleSave()} disabled={saving || !valid}>
            {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
            {creating ? "Book conference" : "Save"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ─── Recordings ───────────────────────────────────────────

function RecordingsView() {
  const [rows, setRows] = useState<GoConfRecording[] | null>(null);
  const [roomFilter, setRoomFilter] = useState("");
  const [appliedRoom, setAppliedRoom] = useState("");
  const [loadErr, setLoadErr] = useState("");
  const [actionErr, setActionErr] = useState("");
  const [playing, setPlaying] = useState<{ id: number; url: string } | null>(null);
  const [fetching, setFetching] = useState<number | null>(null);
  const [toDelete, setToDelete] = useState<GoConfRecording | null>(null);
  const [deleting, setDeleting] = useState(false);
  const urlRef = useRef<string | null>(null);

  const load = useCallback(async (room: string) => {
    try {
      const list = await goApi.conferences.recordings(room || undefined);
      setRows(list ?? []);
      setLoadErr("");
    } catch (err) {
      setLoadErr(errMessage(err, "Couldn't load recordings."));
    }
  }, []);

  useEffect(() => {
    void load(appliedRoom);
  }, [load, appliedRoom]);

  useEffect(
    () => () => {
      if (urlRef.current) URL.revokeObjectURL(urlRef.current);
    },
    []
  );

  const fetchAudio = async (rec: GoConfRecording): Promise<string | null> => {
    if (playing?.id === rec.id) return playing.url;
    setFetching(rec.id);
    setActionErr("");
    try {
      const blob = await goApi.conferences.recordingAudio(rec.id);
      const url = URL.createObjectURL(blob);
      if (urlRef.current) URL.revokeObjectURL(urlRef.current);
      urlRef.current = url;
      setPlaying({ id: rec.id, url });
      return url;
    } catch (err) {
      setActionErr(errMessage(err, "Couldn't load the recording."));
      return null;
    } finally {
      setFetching(null);
    }
  };

  const handleDownload = async (rec: GoConfRecording) => {
    const url = await fetchAudio(rec);
    if (!url) return;
    const a = document.createElement("a");
    a.href = url;
    a.download = `conference-${rec.room}-${rec.id}.wav`;
    document.body.appendChild(a);
    a.click();
    a.remove();
  };

  const handleDelete = async () => {
    if (!toDelete) return;
    setDeleting(true);
    setActionErr("");
    try {
      await goApi.conferences.removeRecording(toDelete.id);
      if (playing?.id === toDelete.id) setPlaying(null);
      setToDelete(null);
      await load(appliedRoom);
    } catch (err) {
      setToDelete(null);
      setActionErr(errMessage(err, "Couldn't delete the recording."));
    } finally {
      setDeleting(false);
    }
  };

  if (loadErr && rows === null) {
    return <InfoBanner tone="danger">{loadErr}</InfoBanner>;
  }

  return (
    <div className="space-y-4">
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          setAppliedRoom(roomFilter.trim());
        }}
      >
        <Input
          value={roomFilter}
          placeholder="Filter by room"
          className="h-8 max-w-48 font-mono text-sm"
          onChange={(e) => setRoomFilter(e.target.value)}
        />
        <Button type="submit" variant="outline" size="sm">Filter</Button>
        {appliedRoom && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => {
              setRoomFilter("");
              setAppliedRoom("");
            }}
          >
            Clear
          </Button>
        )}
      </form>

      {actionErr && <InfoBanner tone="danger">{actionErr}</InfoBanner>}

      {playing && (
        <audio key={playing.url} src={playing.url} controls autoPlay className="w-full" />
      )}

      <SectionCard title="Recordings" icon={Disc} flush>
        {rows === null ? (
          <TableSkeleton cols={5} rows={3} />
        ) : rows.length === 0 ? (
          <p className="px-4 py-8 text-center text-sm text-muted-foreground">No recordings{appliedRoom ? ` for room ${appliedRoom}` : ""}.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-border/50 text-xs text-muted-foreground">
                  <th className="px-4 py-2 text-left font-medium">Room</th>
                  <th className="px-3 py-2 text-left font-medium">Started by</th>
                  <th className="px-3 py-2 text-left font-medium">Started</th>
                  <th className="px-3 py-2 text-left font-medium">Ended</th>
                  <th className="px-3 py-2 text-right font-medium" />
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => {
                  const live = !r.endedAt;
                  return (
                    <tr key={r.id} className="border-b border-border/30 last:border-0 hover:bg-accent/30">
                      <td className="px-4 py-2">
                        <div className="font-medium">{r.roomName || r.room}</div>
                        <div className="font-mono text-[11px] text-muted-foreground">{r.room}</div>
                      </td>
                      <td className="px-3 py-2 font-mono">{r.startedBy || "—"}</td>
                      <td className="px-3 py-2 text-xs">{fmtDateTime(r.startedAt)}</td>
                      <td className="px-3 py-2 text-xs">
                        {live ? <StatusBadge label="Recording" tone="danger" dot /> : fmtDateTime(r.endedAt)}
                      </td>
                      <td className="px-3 py-2">
                        <div className="flex justify-end gap-0.5">
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            disabled={live || fetching === r.id}
                            onClick={() => void fetchAudio(r)}
                            aria-label="Play"
                            title="Play"
                          >
                            {fetching === r.id ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            disabled={live || fetching === r.id}
                            onClick={() => void handleDownload(r)}
                            aria-label="Download"
                            title="Download"
                          >
                            <Download className="h-4 w-4" />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            className="text-muted-foreground hover:text-destructive"
                            disabled={live}
                            onClick={() => setToDelete(r)}
                            aria-label="Delete recording"
                            title={live ? "Stop the recording first" : "Delete"}
                          >
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </SectionCard>

      <ConfirmDialog
        open={!!toDelete}
        title="Delete this recording?"
        description={`The recording of ${toDelete?.roomName || toDelete?.room || "this room"} from ${fmtDateTime(toDelete?.startedAt)} is removed permanently.`}
        confirmLabel="Delete recording"
        busy={deleting}
        onCancel={() => setToDelete(null)}
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}
