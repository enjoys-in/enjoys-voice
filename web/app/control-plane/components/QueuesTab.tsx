"use client";

import { useEffect, useMemo, useState } from "react";
import {
  Headphones,
  PhoneIncoming,
  Clock,
  Users,
  UserCheck,
  CircleDot,
  PauseCircle,
  PhoneCall,
  PhoneOutgoing,
  Loader2,
  Plus,
  Pencil,
  Trash2,
  Save,
  ArrowUp,
  ArrowDown,
  X,
  BarChart3,
} from "lucide-react";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Skeleton } from "@/components/ui/skeleton";
import { ScrollArea } from "@/components/ui/scroll-area";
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
  NumberField,
  PageHeader,
  SectionCard,
  SegmentedTabs,
  SelectField,
  StatusBadge,
  TableSkeleton,
  ToggleRow,
} from "../../components/ui/saas-kit";
import { EmptyState } from "../../components/ui/EmptyState";
import {
  goApi,
  type GoQueue,
  type GoQueueInput,
  type GoQueueOverflow,
  type GoQueueStatsReport,
  type GoQueueStrategy,
  type UserResponse,
} from "../../lib/go-api";
import type { IvrFlowSummary } from "../ivr/ivr.types";
import { useLiveQueues } from "../../hooks/useLiveQueues";
import { useAuthStore } from "../../stores";
import type { QueueAgentState, QueueAgentSnapshot, QueueCallerState } from "../../types";

/** mm:ss for a wait/idle duration in seconds. */
function fmtSecs(secs: number): string {
  const total = Math.max(0, Math.round(secs || 0));
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${s.toString().padStart(2, "0")}`;
}

function fmtPct(ratio: number): string {
  return `${Math.round((ratio || 0) * 1000) / 10}%`;
}

const STRATEGY_LABELS: Record<GoQueueStrategy, string> = {
  "longest-idle": "Longest idle",
  "round-robin": "Round robin",
  sequential: "Sequential",
  "ring-all": "Ring all",
};

const OVERFLOW_LABELS: Record<GoQueueOverflow, string> = {
  "": "None",
  extension: "Extension",
  voicemail: "Voicemail",
  queue: "Another queue",
  ivr: "IVR flow",
};

/** Accent treatment for an agent state. */
function agentStyle(state: QueueAgentState): { tone: string; label: string } {
  switch (state) {
    case "available":
      return { tone: "text-success bg-success/10 border-success/20", label: "Available" };
    case "ringing":
      return { tone: "text-warning bg-warning/10 border-warning/20", label: "Ringing" };
    case "busy":
      return { tone: "text-sky-400 bg-sky-500/10 border-sky-500/20", label: "On Call" };
    case "wrapup":
      return { tone: "text-violet-400 bg-violet-500/10 border-violet-500/20", label: "Wrap-up" };
    case "paused":
      return { tone: "text-orange-400 bg-orange-500/10 border-orange-500/20", label: "Paused" };
    default:
      return { tone: "text-muted-foreground bg-muted/40 border-border", label: "Offline" };
  }
}

/** Accent treatment for a waiting/connected caller. */
function callerStyle(state: QueueCallerState): { tone: string; label: string } {
  switch (state) {
    case "connected":
      return { tone: "text-sky-400 bg-sky-500/10 border-sky-500/20", label: "connected" };
    case "ringing":
      return { tone: "text-warning bg-warning/10 border-warning/20", label: "ringing" };
    case "callback":
      return { tone: "text-violet-400 bg-violet-500/10 border-violet-500/20", label: "callback" };
    case "calling":
      return { tone: "text-fuchsia-400 bg-fuchsia-500/10 border-fuchsia-500/20", label: "calling back" };
    default:
      return { tone: "text-success bg-success/10 border-success/20", label: state || "waiting" };
  }
}

/** One small stat with an icon, for the queue header strip. */
function Stat({ icon: Icon, label, value }: { icon: typeof Users; label: string; value: string | number }) {
  return (
    <div className="flex items-center gap-2">
      <Icon className="h-4 w-4 text-muted-foreground" />
      <div className="leading-tight">
        <div className="text-sm font-semibold">{value}</div>
        <div className="text-[11px] text-muted-foreground">{label}</div>
      </div>
    </div>
  );
}

function AgentCard({
  agent,
  isSelf,
  onTogglePause,
}: {
  agent: QueueAgentSnapshot;
  isSelf: boolean;
  onTogglePause: (paused: boolean) => void;
}) {
  const style = agentStyle(agent.state);
  return (
    <div className="flex items-center justify-between rounded-lg border border-border/50 bg-card/40 px-3 py-2">
      <div className="min-w-0">
        <div className="flex items-center gap-2">
          <span className="truncate text-sm font-medium">{agent.name}</span>
          <span className="text-xs text-muted-foreground">{agent.extension}</span>
        </div>
        <div className="mt-1 flex items-center gap-2">
          <Badge variant="outline" className={`px-1.5 py-0 text-[10px] ${style.tone}`}>
            <CircleDot className="mr-1 h-2.5 w-2.5" />
            {style.label}
          </Badge>
          <span className="text-[11px] text-muted-foreground">{agent.callsHandled} handled</span>
        </div>
      </div>
      {/* Only the logged-in agent may toggle their own availability (the server
          authorizes by the authenticated connection, so others are read-only). */}
      {isSelf && agent.state !== "offline" && (
        <div className="flex items-center gap-2">
          <PauseCircle className="h-3.5 w-3.5 text-muted-foreground" />
          <Switch
            checked={agent.paused}
            onCheckedChange={(checked) => onTogglePause(checked)}
            aria-label="Toggle availability"
          />
        </div>
      )}
    </div>
  );
}

type View = "live" | "manage" | "history";

export function QueuesTab({ users = [] }: { users?: UserResponse[] }) {
  const isAdmin = useAuthStore((s) => !!s.user?.isAdmin);
  const [view, setView] = useState<View>("live");
  const active: View = isAdmin ? view : "live";

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Headphones}
        title="Call Queues"
        description="Hold callers until an agent is free. Callers reach a queue by dialing queue<id>."
        actions={
          isAdmin ? (
            <SegmentedTabs<View>
              value={active}
              onChange={setView}
              options={[
                { value: "live", label: "Live" },
                { value: "manage", label: "Manage" },
                { value: "history", label: "History" },
              ]}
            />
          ) : undefined
        }
      />
      {active === "live" && <LiveView isAdmin={isAdmin} />}
      {active === "manage" && <ManageView users={users} />}
      {active === "history" && <HistoryView />}
    </div>
  );
}

// ─── Live ───────────────────────────────────────────────

function LiveView({ isAdmin }: { isAdmin: boolean }) {
  const { queues, connected, setPaused } = useLiveQueues();
  const myExt = useAuthStore((s) => s.user?.extension ?? "");

  const sorted = useMemo(
    () => [...queues].sort((a, b) => a.name.localeCompare(b.name)),
    [queues],
  );

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-end gap-2 text-xs text-muted-foreground">
        <span className={`h-2 w-2 rounded-full ${connected ? "bg-success" : "bg-muted-foreground"}`} />
        {connected ? "Live" : "Reconnecting…"}
      </div>

      {sorted.length === 0 ? (
        <EmptyState
          icon={<Headphones className="h-5 w-5" />}
          title="No queues running"
          description={
            isAdmin
              ? "Create a queue under Manage. It shows up here within a few seconds."
              : "An admin hasn't set up any call queues yet."
          }
        />
      ) : (
        sorted.map((q) => (
          <Card key={q.id}>
            <CardHeader className="pb-3">
              <div className="flex items-center justify-between">
                <CardTitle className="flex items-center gap-2 text-base">
                  {q.name}
                  <span className="font-mono text-xs font-normal text-muted-foreground">queue{q.id}</span>
                </CardTitle>
                <Badge variant="outline" className="text-[10px]">
                  {STRATEGY_LABELS[q.strategy as GoQueueStrategy] ?? q.strategy}
                </Badge>
              </div>
              <div className="mt-3 grid grid-cols-2 gap-3 sm:grid-cols-5">
                <Stat icon={PhoneIncoming} label="Waiting" value={q.stats.waiting} />
                <Stat icon={PhoneCall} label="Connected" value={q.stats.connected} />
                <Stat icon={UserCheck} label="Agents free" value={`${q.stats.agentsAvailable}/${q.stats.agentsTotal}`} />
                <Stat icon={Clock} label="Longest wait" value={fmtSecs(q.stats.longestWaitSecs)} />
                <Stat icon={PhoneOutgoing} label="Callbacks" value={q.stats.callbacks ?? 0} />
              </div>
            </CardHeader>
            <CardContent className="space-y-4">
              <div>
                <div className="mb-2 flex items-center gap-2 text-xs font-medium text-muted-foreground">
                  <PhoneIncoming className="h-3.5 w-3.5" /> Callers
                </div>
                {q.callers.length === 0 ? (
                  <p className="text-xs text-muted-foreground">No callers in queue.</p>
                ) : (
                  <ScrollArea className="max-h-44">
                    <div className="space-y-2 pr-2">
                      {q.callers.map((c) => {
                        const style = callerStyle(c.state);
                        return (
                          <div
                            key={c.id}
                            className="flex items-center justify-between rounded-lg border border-border/50 bg-card/40 px-3 py-2"
                          >
                            <div className="flex min-w-0 items-center gap-2.5">
                              {!!c.position && (
                                <span className="w-6 shrink-0 text-center font-mono text-xs font-semibold text-muted-foreground">
                                  #{c.position}
                                </span>
                              )}
                              <div className="min-w-0">
                                <div className="truncate text-sm font-medium">{c.fromName || c.from}</div>
                                <div className="text-[11px] text-muted-foreground">{c.from}</div>
                              </div>
                            </div>
                            <div className="flex items-center gap-3">
                              {!!c.priority && (
                                <Badge variant="outline" className="px-1.5 py-0 text-[10px]" title="Priority">
                                  P{c.priority}
                                </Badge>
                              )}
                              {c.state !== "waiting" && c.state !== "callback" && c.agent && (
                                <span className="text-[11px] text-muted-foreground">→ {c.agent}</span>
                              )}
                              <Badge variant="outline" className={`px-1.5 py-0 text-[10px] ${style.tone}`}>
                                {(c.state === "ringing" || c.state === "calling") && (
                                  <Loader2 className="mr-1 h-2.5 w-2.5 animate-spin" />
                                )}
                                {c.state === "callback" && <PhoneOutgoing className="mr-1 h-2.5 w-2.5" />}
                                {style.label}
                              </Badge>
                              <span className="w-10 text-right text-xs tabular-nums text-muted-foreground">
                                {fmtSecs(c.waitingSecs)}
                              </span>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </ScrollArea>
                )}
              </div>

              <div>
                <div className="mb-2 flex items-center gap-2 text-xs font-medium text-muted-foreground">
                  <Users className="h-3.5 w-3.5" /> Agents
                </div>
                {q.agents.length === 0 ? (
                  <p className="text-xs text-muted-foreground">No agents assigned.</p>
                ) : (
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {q.agents.map((a) => (
                      <AgentCard
                        key={a.extension}
                        agent={a}
                        isSelf={a.extension === myExt}
                        onTogglePause={(paused) => setPaused(paused, q.id)}
                      />
                    ))}
                  </div>
                )}
              </div>
            </CardContent>
          </Card>
        ))
      )}
    </div>
  );
}

// ─── Manage ─────────────────────────────────────────────

function errMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

function describeOverflow(q: GoQueue): string {
  if (!q.overflowType) return "No overflow";
  return `Overflow → ${OVERFLOW_LABELS[q.overflowType]}${q.overflowTarget ? ` ${q.overflowTarget}` : ""}`;
}

function ManageView({ users }: { users: UserResponse[] }) {
  const [queues, setQueues] = useState<GoQueue[] | null>(null);
  const [flows, setFlows] = useState<IvrFlowSummary[]>([]);
  const [loadErr, setLoadErr] = useState("");
  const [actionErr, setActionErr] = useState("");
  const [draft, setDraft] = useState<GoQueue | null>(null);
  const [creating, setCreating] = useState(false);
  const [toDelete, setToDelete] = useState<GoQueue | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = async () => {
    try {
      const [list, flowList] = await Promise.all([
        goApi.queues.list(),
        goApi.ivr.listFlows().catch(() => [] as IvrFlowSummary[]),
      ]);
      setQueues(list ?? []);
      setFlows(flowList);
      setLoadErr("");
    } catch (err) {
      setLoadErr(errMessage(err, "Couldn't load queues."));
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const openCreate = () => {
    setCreating(true);
    setDraft({
      id: 0,
      slug: "",
      name: "",
      strategy: "longest-idle",
      moh: "",
      ringTimeoutSecs: 0,
      maxWaitSecs: 0,
      wrapUpSecs: 0,
      announceSecs: 0,
      offerCallback: false,
      overflowType: "",
      overflowTarget: "",
      serviceLevelSecs: 20,
      enabled: true,
      members: [],
      createdAt: "",
      updatedAt: "",
    });
  };

  const toggleEnabled = async (q: GoQueue) => {
    setActionErr("");
    try {
      await goApi.queues.update(q.id, { enabled: !q.enabled });
      await load();
    } catch (err) {
      setActionErr(errMessage(err, "Couldn't update the queue."));
    }
  };

  const handleDelete = async () => {
    if (!toDelete) return;
    setDeleting(true);
    setActionErr("");
    try {
      await goApi.queues.remove(toDelete.id);
      setToDelete(null);
      await load();
    } catch (err) {
      setToDelete(null);
      setActionErr(errMessage(err, "Couldn't delete the queue."));
    } finally {
      setDeleting(false);
    }
  };

  if (loadErr && queues === null) {
    return <InfoBanner tone="danger">{loadErr}</InfoBanner>;
  }

  return (
    <div className="space-y-4">
      <div className="flex justify-end">
        <Button onClick={openCreate}>
          <Plus className="h-4 w-4" /> New queue
        </Button>
      </div>

      {actionErr && <InfoBanner tone="danger">{actionErr}</InfoBanner>}

      {queues === null ? (
        <div className="space-y-2">
          <Skeleton className="h-20 w-full rounded-xl" />
          <Skeleton className="h-20 w-full rounded-xl" />
        </div>
      ) : queues.length === 0 ? (
        <EmptyState
          icon={<Headphones className="h-5 w-5" />}
          title="No queues yet"
          description="Create a queue, add agents, and send callers to it from an IVR flow or by dialing queue<id>."
          action={
            <Button onClick={openCreate}>
              <Plus className="h-4 w-4" /> Create first queue
            </Button>
          }
        />
      ) : (
        <div className="grid gap-3">
          {queues.map((q) => (
            <Card key={q.id} className="border-border/60 bg-card/70">
              <CardContent className="flex flex-wrap items-center justify-between gap-3 p-4">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <Headphones className="h-4 w-4 shrink-0 text-primary" />
                    <span className="truncate font-semibold">{q.name}</span>
                    <span className="font-mono text-xs text-muted-foreground">queue{q.slug}</span>
                    <StatusBadge
                      label={q.enabled ? "Active" : "Disabled"}
                      tone={q.enabled ? "success" : "neutral"}
                      dot={q.enabled}
                    />
                  </div>
                  <p className="mt-1 text-xs text-muted-foreground">
                    {STRATEGY_LABELS[q.strategy] ?? q.strategy} ·{" "}
                    {(q.members ?? []).length === 0
                      ? "no agents"
                      : `${q.members.length} agent${q.members.length === 1 ? "" : "s"}: ${q.members.map((m) => m.extension).join(", ")}`}{" "}
                    · {describeOverflow(q)}
                    {q.offerCallback ? " · callback on" : ""}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <Switch checked={q.enabled} onCheckedChange={() => void toggleEnabled(q)} aria-label="Toggle queue" />
                  <Button variant="ghost" size="icon-sm" onClick={() => { setCreating(false); setDraft(q); }} aria-label="Edit queue">
                    <Pencil className="h-4 w-4" />
                  </Button>
                  <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-destructive" onClick={() => setToDelete(q)} aria-label="Delete queue">
                    <Trash2 className="h-4 w-4" />
                  </Button>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      <QueueDialog
        draft={draft}
        creating={creating}
        queues={queues ?? []}
        flows={flows}
        users={users}
        onClose={() => setDraft(null)}
        onSaved={async () => {
          setDraft(null);
          await load();
        }}
      />

      <ConfirmDialog
        open={!!toDelete}
        title={`Delete queue "${toDelete?.name ?? ""}"?`}
        description="Callers can no longer reach it, and IVR blocks pointing at it stop working. This can't be undone."
        confirmLabel="Delete queue"
        busy={deleting}
        onCancel={() => setToDelete(null)}
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}

type MemberRow = { extension: string; skills: string };

const SLUG_RE = /^[a-z0-9]{2,32}$/;
const SKILL_RE = /^[a-z0-9_-]+$/;

function parseSkills(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((s) => s.trim().toLowerCase())
    .filter(Boolean);
}

function skillsError(text: string): string | undefined {
  const skills = parseSkills(text);
  if (skills.some((s) => !SKILL_RE.test(s))) return "Use a-z, 0-9, _ and - only";
  if (skills.length > 10) return "At most 10 skills";
  return undefined;
}

function QueueDialog({
  draft,
  creating,
  queues,
  flows,
  users,
  onClose,
  onSaved,
}: {
  draft: GoQueue | null;
  creating: boolean;
  queues: GoQueue[];
  flows: IvrFlowSummary[];
  users: UserResponse[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [slug, setSlug] = useState("");
  const [name, setName] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [strategy, setStrategy] = useState<GoQueueStrategy>("longest-idle");
  const [members, setMembers] = useState<MemberRow[]>([]);
  const [newExt, setNewExt] = useState("");
  const [moh, setMoh] = useState("");
  const [ringTimeoutSecs, setRingTimeoutSecs] = useState(0);
  const [maxWaitSecs, setMaxWaitSecs] = useState(0);
  const [wrapUpSecs, setWrapUpSecs] = useState(0);
  const [announceSecs, setAnnounceSecs] = useState(0);
  const [offerCallback, setOfferCallback] = useState(false);
  const [overflowType, setOverflowType] = useState<GoQueueOverflow>("");
  const [overflowTarget, setOverflowTarget] = useState("");
  const [serviceLevelSecs, setServiceLevelSecs] = useState(20);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!draft) return;
    setSlug(draft.slug);
    setName(draft.name);
    setEnabled(draft.enabled);
    setStrategy(draft.strategy || "longest-idle");
    setMembers((draft.members ?? []).map((m) => ({ extension: m.extension, skills: (m.skills ?? []).join(", ") })));
    setNewExt("");
    setMoh(draft.moh ?? "");
    setRingTimeoutSecs(draft.ringTimeoutSecs ?? 0);
    setMaxWaitSecs(draft.maxWaitSecs ?? 0);
    setWrapUpSecs(draft.wrapUpSecs ?? 0);
    setAnnounceSecs(draft.announceSecs ?? 0);
    setOfferCallback(!!draft.offerCallback);
    setOverflowType(draft.overflowType ?? "");
    setOverflowTarget(draft.overflowTarget ?? "");
    setServiceLevelSecs(draft.serviceLevelSecs || 20);
    setError("");
  }, [draft]);

  const userName = (ext: string) => users.find((u) => u.extension === ext)?.name;

  const addMember = () => {
    const ext = newExt.trim();
    if (!ext || members.some((m) => m.extension === ext)) return;
    setMembers([...members, { extension: ext, skills: "" }]);
    setNewExt("");
  };
  const moveMember = (i: number, dir: -1 | 1) => {
    const j = i + dir;
    if (j < 0 || j >= members.length) return;
    const next = [...members];
    [next[i], next[j]] = [next[j], next[i]];
    setMembers(next);
  };
  const updateMember = (i: number, skills: string) =>
    setMembers(members.map((m, idx) => (idx === i ? { ...m, skills } : m)));
  const removeMember = (i: number) => setMembers(members.filter((_, idx) => idx !== i));

  const otherQueues = queues.filter((q) => q.slug !== slug);
  const slugErr = creating && slug && !SLUG_RE.test(slug) ? "2-32 lowercase letters or digits" : undefined;
  const memberErr = members.some((m) => skillsError(m.skills));
  const needsTarget = overflowType !== "";
  const valid =
    SLUG_RE.test(slug) &&
    name.trim() !== "" &&
    !memberErr &&
    (!needsTarget || overflowTarget.trim() !== "");

  const handleSave = async () => {
    if (!draft || saving || !valid) return;
    setSaving(true);
    setError("");
    const payload: GoQueueInput = {
      name: name.trim(),
      enabled,
      strategy,
      members: members.map((m) => ({ extension: m.extension, skills: parseSkills(m.skills) })),
      moh: moh.trim(),
      ringTimeoutSecs,
      maxWaitSecs,
      wrapUpSecs,
      announceSecs,
      offerCallback,
      overflowType,
      overflowTarget: needsTarget ? overflowTarget.trim() : "",
      serviceLevelSecs,
    };
    try {
      if (creating) await goApi.queues.create({ ...payload, slug });
      else await goApi.queues.update(draft.id, payload);
      onSaved();
    } catch (err) {
      setError(errMessage(err, "Couldn't save the queue."));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={!!draft} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{creating ? "New queue" : `Edit ${draft?.name ?? "queue"}`}</DialogTitle>
          <DialogDescription>Agents, ring strategy, hold experience and where callers go when nobody answers.</DialogDescription>
        </DialogHeader>

        <div className="grid gap-4 py-1">
          <div className="grid gap-4 sm:grid-cols-2">
            <FormField
              label="Queue id"
              error={slugErr}
              hint={creating ? `Callers dial queue${slug || "<id>"}. Can't be changed later.` : "Can't be changed."}
            >
              <Input
                value={slug}
                maxLength={32}
                placeholder="support"
                disabled={!creating}
                className="font-mono"
                onChange={(e) => setSlug(e.target.value.toLowerCase().replace(/[^a-z0-9]/g, ""))}
              />
            </FormField>
            <FormField label="Name">
              <Input value={name} maxLength={80} placeholder="Support" onChange={(e) => setName(e.target.value)} />
            </FormField>
            <SelectField
              label="Ring strategy"
              value={strategy}
              options={(Object.keys(STRATEGY_LABELS) as GoQueueStrategy[]).map((s) => ({ value: s, label: STRATEGY_LABELS[s] }))}
              onChange={(v) => setStrategy(v as GoQueueStrategy)}
            />
            <FormField label="Hold music" hint="Blank uses the default hold music">
              <Input value={moh} placeholder="local_stream://moh" className="font-mono" onChange={(e) => setMoh(e.target.value)} />
            </FormField>
          </div>

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-foreground/80">Agents</span>
              <span className="text-[11px] text-muted-foreground">Order is the ring order for sequential</span>
            </div>
            {members.length === 0 && <p className="text-xs text-muted-foreground">No agents yet.</p>}
            {members.map((m, i) => {
              const err = skillsError(m.skills);
              return (
                <div key={m.extension} className="rounded-lg border border-border/50 p-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="w-5 text-center font-mono text-xs text-muted-foreground">{i + 1}</span>
                    <span className="min-w-24 font-mono text-sm">{m.extension}</span>
                    {userName(m.extension) && (
                      <span className="truncate text-xs text-muted-foreground">{userName(m.extension)}</span>
                    )}
                    <Input
                      value={m.skills}
                      placeholder="skills, e.g. billing, spanish"
                      className="h-8 min-w-40 flex-1 font-mono text-xs"
                      onChange={(e) => updateMember(i, e.target.value)}
                    />
                    <div className="flex items-center">
                      <Button variant="ghost" size="icon-sm" disabled={i === 0} onClick={() => moveMember(i, -1)} aria-label="Move up">
                        <ArrowUp className="h-3.5 w-3.5" />
                      </Button>
                      <Button variant="ghost" size="icon-sm" disabled={i === members.length - 1} onClick={() => moveMember(i, 1)} aria-label="Move down">
                        <ArrowDown className="h-3.5 w-3.5" />
                      </Button>
                      <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-destructive" onClick={() => removeMember(i)} aria-label="Remove agent">
                        <X className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  </div>
                  {err && <p className="mt-1 pl-7 text-[11px] text-destructive">{err}</p>}
                </div>
              );
            })}
            <div className="flex items-center gap-2">
              <Input
                value={newExt}
                list="queue-agent-directory"
                placeholder="Add extension, e.g. 1001"
                className="h-8 max-w-60 font-mono text-sm"
                onChange={(e) => setNewExt(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    addMember();
                  }
                }}
              />
              <datalist id="queue-agent-directory">
                {users
                  .filter((u) => !members.some((m) => m.extension === u.extension))
                  .map((u) => (
                    <option key={u.extension} value={u.extension}>
                      {u.name}
                    </option>
                  ))}
              </datalist>
              <Button variant="outline" size="sm" onClick={addMember} disabled={!newExt.trim()}>
                <Plus className="h-3.5 w-3.5" /> Add agent
              </Button>
            </div>
          </div>

          <div className="grid gap-4 sm:grid-cols-3">
            <NumberField label="Ring timeout (s)" value={ringTimeoutSecs} min={0} max={300} hint="0 = 20s; else 5-300" onChange={setRingTimeoutSecs} />
            <NumberField label="Max wait (s)" value={maxWaitSecs} min={0} max={7200} hint="0 = 300s; else 30-7200" onChange={setMaxWaitSecs} />
            <NumberField label="Wrap-up (s)" value={wrapUpSecs} min={0} max={600} hint="Agent rest after each call" onChange={setWrapUpSecs} />
            <NumberField label="Announce every (s)" value={announceSecs} min={0} max={600} hint="0 = off; else 20-600" onChange={setAnnounceSecs} />
            <NumberField label="Service level (s)" value={serviceLevelSecs} min={5} max={600} hint="Answer target, 5-600" onChange={setServiceLevelSecs} />
          </div>

          <div className="grid gap-4 sm:grid-cols-2">
            <SelectField
              label="Overflow"
              value={overflowType || "none"}
              hint="Where callers go on timeout or when the queue is unavailable"
              options={(Object.keys(OVERFLOW_LABELS) as GoQueueOverflow[]).map((t) => ({ value: t || "none", label: OVERFLOW_LABELS[t] }))}
              onChange={(v) => {
                setOverflowType((v === "none" ? "" : v) as GoQueueOverflow);
                setOverflowTarget("");
              }}
            />
            {overflowType === "extension" && (
              <FormField label="Extension">
                <Input value={overflowTarget} placeholder="1002" className="font-mono" onChange={(e) => setOverflowTarget(e.target.value)} />
              </FormField>
            )}
            {overflowType === "voicemail" && (
              <FormField label="Mailbox extension">
                <Input value={overflowTarget} placeholder="1001" className="font-mono" onChange={(e) => setOverflowTarget(e.target.value)} />
              </FormField>
            )}
            {overflowType === "queue" && (
              <SelectField
                label="Queue"
                value={overflowTarget}
                disabled={otherQueues.length === 0}
                placeholder={otherQueues.length === 0 ? "No other queues" : "Select queue"}
                options={otherQueues.map((q) => ({ value: q.slug, label: `${q.name} (${q.slug})` }))}
                onChange={setOverflowTarget}
              />
            )}
            {overflowType === "ivr" &&
              (flows.length > 0 ? (
                <SelectField
                  label="IVR flow"
                  value={overflowTarget}
                  placeholder="Select an IVR flow"
                  options={flows.map((f) => ({ value: f.extension, label: `${f.name} (${f.extension})` }))}
                  onChange={setOverflowTarget}
                />
              ) : (
                <FormField label="IVR flow entry extension">
                  <Input value={overflowTarget} placeholder="6000" className="font-mono" onChange={(e) => setOverflowTarget(e.target.value)} />
                </FormField>
              ))}
          </div>

          <div className="rounded-lg border border-border/50 px-3 py-1.5">
            <ToggleRow
              label="Offer callback"
              hint="Callers may press 1 to hang up and be called back, keeping their place."
              checked={offerCallback}
              onChange={setOfferCallback}
            />
            <ToggleRow label="Queue enabled" hint="Disabled queues take the unavailable path." checked={enabled} onChange={setEnabled} />
          </div>

          {error && <InfoBanner tone="danger">{error}</InfoBanner>}
        </div>

        <DialogFooter>
          <Button variant="ghost" onClick={onClose} disabled={saving}>Cancel</Button>
          <Button onClick={() => void handleSave()} disabled={saving || !valid}>
            {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
            {creating ? "Create queue" : "Save"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// ─── History ────────────────────────────────────────────

const RANGES = [
  { value: "1", label: "Today" },
  { value: "7", label: "7 days" },
  { value: "30", label: "30 days" },
];

function HistoryView() {
  const [days, setDays] = useState("7");
  const [report, setReport] = useState<GoQueueStatsReport | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    setLoading(true);
    setError("");
    goApi.queues
      .stats(Number(days))
      .then((r) => active && setReport(r))
      .catch((err) => active && setError(errMessage(err, "Couldn't load queue history.")))
      .finally(() => active && setLoading(false));
    return () => {
      active = false;
    };
  }, [days]);

  const queueRows = report?.queues ?? [];
  const agentRows = report?.agents ?? [];
  const th = "px-3 py-2 text-right font-medium";

  return (
    <div className="space-y-4">
      <div className="flex justify-end">
        <SegmentedTabs value={days} onChange={setDays} options={RANGES} />
      </div>

      {error && <InfoBanner tone="danger">{error}</InfoBanner>}

      <SectionCard title="Queues" icon={BarChart3} flush>
        {loading ? (
          <TableSkeleton cols={10} rows={3} />
        ) : queueRows.length === 0 ? (
          <p className="px-4 py-8 text-center text-sm text-muted-foreground">No queue calls in this period.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-border/50 text-xs text-muted-foreground">
                  <th className="px-4 py-2 text-left font-medium">Queue</th>
                  <th className={th}>Offered</th>
                  <th className={th}>Answered</th>
                  <th className={th}>Abandoned</th>
                  <th className={th}>Timed out</th>
                  <th className={th}>Overflow</th>
                  <th className={th}>Callbacks</th>
                  <th className={th}>Avg answer</th>
                  <th className={th}>Avg talk</th>
                  <th className={th}>Service level</th>
                </tr>
              </thead>
              <tbody>
                {queueRows.map((r) => (
                  <tr key={r.queue} className="border-b border-border/30 last:border-0 hover:bg-accent/30">
                    <td className="px-4 py-2">
                      <div className="font-medium">{r.name || r.queue}</div>
                      <div className="font-mono text-[11px] text-muted-foreground">{r.queue}</div>
                    </td>
                    <td className="px-3 py-2 text-right tabular-nums">{r.offered}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{r.answered}</td>
                    <td className="px-3 py-2 text-right tabular-nums">
                      {r.abandoned}
                      <span className="ml-1 text-[11px] text-muted-foreground">({fmtPct(r.abandonRate)})</span>
                    </td>
                    <td className="px-3 py-2 text-right tabular-nums">{r.timedOut}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{r.overflowed}</td>
                    <td className="px-3 py-2 text-right tabular-nums">
                      {r.callbacksDone}/{r.callbacks}
                    </td>
                    <td className="px-3 py-2 text-right tabular-nums">{fmtSecs(r.avgAnswerSecs)}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{fmtSecs(r.avgTalkSecs)}</td>
                    <td className="px-3 py-2 text-right tabular-nums">
                      {fmtPct(r.serviceLevel)}
                      <div className="text-[11px] text-muted-foreground">within {r.serviceLevelSecs}s</div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </SectionCard>

      <SectionCard title="Agents" icon={Users} flush>
        {loading ? (
          <TableSkeleton cols={4} rows={3} />
        ) : agentRows.length === 0 ? (
          <p className="px-4 py-8 text-center text-sm text-muted-foreground">No answered queue calls in this period.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-border/50 text-xs text-muted-foreground">
                  <th className="px-4 py-2 text-left font-medium">Agent</th>
                  <th className={th}>Answered</th>
                  <th className={th}>Avg talk</th>
                  <th className={th}>Total talk</th>
                </tr>
              </thead>
              <tbody>
                {agentRows.map((a) => (
                  <tr key={a.extension} className="border-b border-border/30 last:border-0 hover:bg-accent/30">
                    <td className="px-4 py-2">
                      <span className="font-medium">{a.name || a.extension}</span>
                      {a.name && <span className="ml-2 font-mono text-[11px] text-muted-foreground">{a.extension}</span>}
                    </td>
                    <td className="px-3 py-2 text-right tabular-nums">{a.answered}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{fmtSecs(a.avgTalkSecs)}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{fmtSecs(a.totalTalkSecs)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </SectionCard>
    </div>
  );
}
