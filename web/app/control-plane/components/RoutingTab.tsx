"use client";

import { useEffect, useMemo, useState } from "react";
import {
  Plus,
  Pencil,
  Trash2,
  Save,
  Loader2,
  Waypoints,
  Workflow,
  PhoneCall,
  PhoneOutgoing,
  Voicemail,
  Bot,
  Users,
} from "lucide-react";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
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
  NumberField,
  PageHeader,
  SegmentedTabs,
  SelectField,
  StatusBadge,
  ToggleRow,
} from "../../components/ui/saas-kit";
import { EmptyState } from "../../components/ui/EmptyState";
import {
  goApi,
  type GoRingGroup,
  type GoRoutingRule,
  type GoRoutingRuleInput,
  type GoRoutingMatchType,
  type GoRoutingDestinationType,
  type GoRoutingTimeMatch,
  type UserResponse,
} from "../../lib/go-api";
import type { IvrFlowSummary } from "../ivr/ivr.types";
import { useAuthStore } from "../../stores";
import { RingGroupsView } from "./RingGroupsView";
import { BlockListView } from "./BlockListView";

type DestKind = GoRoutingRule["destinationType"];

const DEST_META: Record<DestKind, { label: string; icon: typeof Workflow }> = {
  ivr: { label: "IVR flow", icon: Workflow },
  extension: { label: "Extension", icon: PhoneCall },
  pstn: { label: "PSTN number", icon: PhoneOutgoing },
  voicemail: { label: "Voicemail", icon: Voicemail },
  ring_group: { label: "Ring group", icon: Users },
  ai_agent: { label: "AI agent (unsupported)", icon: Bot },
};

const DAY_LABELS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

const TIME_OPTIONS: { value: string; label: string }[] = [
  { value: "any", label: "Any time" },
  { value: "open", label: "Business hours open" },
  { value: "closed", label: "Business hours closed" },
  { value: "window", label: "Custom window" },
];

const CALLER_TOKEN_RE = /^(anonymous|\+?\d{1,15}\*?)$/i;

function errMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

function timeToMinutes(value: string): number {
  const [h, m] = value.split(":");
  const hours = Number(h);
  const mins = Number(m);
  if (!Number.isFinite(hours) || !Number.isFinite(mins)) return NaN;
  return hours * 60 + mins;
}

function minutesToTime(min: number): string {
  const clamped = Math.max(0, Math.min(1439, min || 0));
  return `${String(Math.floor(clamped / 60)).padStart(2, "0")}:${String(clamped % 60).padStart(2, "0")}`;
}

function parseDays(days: string): number[] {
  const parsed = days
    .split(",")
    .map((d) => d.trim())
    .filter(Boolean)
    .map(Number)
    .filter((d) => Number.isInteger(d) && d >= 0 && d <= 6);
  return [...new Set(parsed)].sort((a, b) => a - b);
}

function parseCallers(text: string): string[] {
  return text
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

/** "1,2,3,4,5" → "Mon–Fri"; runs of 3+ consecutive days collapse. */
function describeDays(days: number[]): string {
  if (days.length === 0 || days.length === 7) return "Every day";
  const parts: string[] = [];
  let i = 0;
  while (i < days.length) {
    let j = i;
    while (j + 1 < days.length && days[j + 1] === days[j] + 1) j++;
    if (j - i >= 2) parts.push(`${DAY_LABELS[days[i]]}–${DAY_LABELS[days[j]]}`);
    else for (let k = i; k <= j; k++) parts.push(DAY_LABELS[days[k]]);
    i = j + 1;
  }
  return parts.join(", ");
}

function describeTime(rule: GoRoutingRule): string | null {
  switch (rule.timeMatch) {
    case "open":
      return "Open hours";
    case "closed":
      return "Closed hours";
    case "window": {
      const span =
        rule.startMinute === rule.endMinute
          ? "all day"
          : `${minutesToTime(rule.startMinute)}–${minutesToTime(rule.endMinute)}`;
      return `${describeDays(parseDays(rule.days ?? ""))} ${span}`;
    }
    default:
      return null;
  }
}

function describeDestination(rule: GoRoutingRule, flows: IvrFlowSummary[], groups: GoRingGroup[]): string {
  if (rule.destinationType === "voicemail") return "";
  if (rule.destinationType === "ivr") {
    const flow = flows.find((f) => f.extension === rule.destinationValue);
    return flow ? ` · ${flow.name} (${flow.extension})` : ` · ${rule.destinationValue}`;
  }
  if (rule.destinationType === "ring_group") {
    const g = groups.find((x) => x.extension === rule.destinationValue);
    return g ? ` · ${g.name} (${g.extension})` : ` · ${rule.destinationValue}`;
  }
  if (rule.destinationType === "ai_agent") return ` · #${rule.destinationValue}`;
  return ` · ${rule.destinationValue}`;
}

type View = "rules" | "ringgroups" | "blocklist";

export function RoutingTab({ users = [] }: { users?: UserResponse[] }) {
  const isAdmin = useAuthStore((s) => !!s.user?.isAdmin);
  const [view, setView] = useState<View>("rules");
  const active: View = isAdmin ? view : "rules";

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Waypoints}
        title="Inbound Call Routing"
        description="Route inbound calls by number, caller and time to IVR menus, extensions, ring groups, PSTN numbers, or voicemail."
        actions={
          isAdmin ? (
            <SegmentedTabs<View>
              value={active}
              onChange={setView}
              options={[
                { value: "rules", label: "Rules" },
                { value: "ringgroups", label: "Ring groups" },
                { value: "blocklist", label: "Block list" },
              ]}
            />
          ) : undefined
        }
      />
      {active === "rules" && <RulesView />}
      {active === "ringgroups" && <RingGroupsView users={users} />}
      {active === "blocklist" && <BlockListView />}
    </div>
  );
}

// ─── Rules ──────────────────────────────────────────────

function RulesView() {
  const myExt = useAuthStore((s) => s.user?.extension) ?? "";
  const [rules, setRules] = useState<GoRoutingRule[] | null>(null);
  const [flows, setFlows] = useState<IvrFlowSummary[]>([]);
  const [groups, setGroups] = useState<GoRingGroup[]>([]);
  const [loadErr, setLoadErr] = useState("");
  const [actionErr, setActionErr] = useState("");
  const [draft, setDraft] = useState<GoRoutingRule | null>(null);
  const [creating, setCreating] = useState(false);
  const [toDelete, setToDelete] = useState<GoRoutingRule | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = async () => {
    try {
      const [list, flowList, groupList] = await Promise.all([
        goApi.routing.list(),
        goApi.ivr.listFlows().catch(() => [] as IvrFlowSummary[]),
        goApi.ringGroups.list().catch(() => [] as GoRingGroup[]),
      ]);
      setRules(list ?? []);
      setFlows(flowList);
      setGroups(groupList ?? []);
      setLoadErr("");
    } catch (err) {
      setLoadErr(errMessage(err, "Couldn't load your routing rules."));
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const sorted = useMemo(
    () =>
      [...(rules ?? [])].sort(
        (a, b) =>
          Number(a.matchType === "all") - Number(b.matchType === "all") ||
          (a.priority ?? 0) - (b.priority ?? 0) ||
          a.id - b.id,
      ),
    [rules],
  );

  const openCreate = () => {
    setCreating(true);
    setDraft({
      id: 0,
      ownerExtension: myExt,
      matchType: "all",
      matchNumber: "",
      destinationType: "ivr",
      destinationValue: "",
      priority: 100,
      callerMatch: "",
      timeMatch: "",
      days: "1,2,3,4,5",
      startMinute: 540,
      endMinute: 1020,
      enabled: true,
      createdAt: "",
      updatedAt: "",
    });
  };

  const toggleEnabled = async (rule: GoRoutingRule) => {
    setActionErr("");
    try {
      await goApi.routing.update(rule.id, { enabled: !rule.enabled });
      await load();
    } catch (err) {
      setActionErr(errMessage(err, "Couldn't update the rule."));
    }
  };

  const handleDelete = async () => {
    if (!toDelete) return;
    setDeleting(true);
    setActionErr("");
    try {
      await goApi.routing.remove(toDelete.id);
      setToDelete(null);
      await load();
    } catch (err) {
      setToDelete(null);
      setActionErr(errMessage(err, "Couldn't delete the rule."));
    } finally {
      setDeleting(false);
    }
  };

  if (loadErr && rules === null) {
    return <InfoBanner tone="danger">{loadErr}</InfoBanner>;
  }

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-3">
        <p className="text-xs text-muted-foreground">
          Number-specific rules are tried before catch-all ones; within each, lower priority first.
        </p>
        <Button onClick={openCreate}>
          <Plus className="h-4 w-4" /> Add rule
        </Button>
      </div>

      {actionErr && <InfoBanner tone="danger">{actionErr}</InfoBanner>}

      {rules === null ? (
        <div className="space-y-2">
          <Skeleton className="h-20 w-full rounded-xl" />
          <Skeleton className="h-20 w-full rounded-xl" />
        </div>
      ) : sorted.length === 0 ? (
        <EmptyState
          icon={<Waypoints className="h-5 w-5" />}
          title="No routing rules yet"
          description="Route inbound calls into an IVR flow, another extension, a ring group, PSTN, or voicemail."
          action={
            <Button onClick={openCreate}>
              <Plus className="h-4 w-4" /> Add first rule
            </Button>
          }
        />
      ) : (
        <div className="grid gap-3">
          {sorted.map((rule) => {
            const meta = DEST_META[rule.destinationType] ?? { label: rule.destinationType, icon: Waypoints };
            const DestIcon = meta.icon;
            const callers = parseCallers(rule.callerMatch ?? "");
            const time = describeTime(rule);
            return (
              <Card key={rule.id} className="border-border/60 bg-card/70">
                <CardContent className="flex flex-wrap items-center justify-between gap-3 p-4">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <Waypoints className="h-4 w-4 shrink-0 text-primary" />
                      <span className="truncate font-semibold">
                        {rule.matchType === "all" ? "All inbound calls" : `Calls to ${rule.matchNumber}`}
                      </span>
                      <Badge variant="outline" className="px-1.5 py-0 font-mono text-[10px]" title="Priority">
                        P{rule.priority ?? 0}
                      </Badge>
                      <StatusBadge
                        label={rule.enabled ? "Active" : "Paused"}
                        tone={rule.enabled ? "success" : "neutral"}
                        dot={rule.enabled}
                      />
                    </div>
                    <p
                      className={`mt-1 flex items-center gap-1.5 text-xs ${rule.destinationType === "ai_agent" ? "text-warning" : "text-muted-foreground"}`}
                    >
                      <DestIcon className="h-3.5 w-3.5 shrink-0" />
                      <span>
                        {meta.label}
                        {describeDestination(rule, flows, groups)}
                      </span>
                    </p>
                    {(callers.length > 0 || time) && (
                      <div className="mt-2 flex flex-wrap gap-1.5">
                        {callers.length > 0 && (
                          <Badge variant="secondary" className="text-[10px]">
                            Callers: {callers.join(", ")}
                          </Badge>
                        )}
                        {time && (
                          <Badge variant="secondary" className="text-[10px]">
                            {time}
                          </Badge>
                        )}
                      </div>
                    )}
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <Switch checked={rule.enabled} onCheckedChange={() => void toggleEnabled(rule)} aria-label="Toggle rule" />
                    <Button variant="ghost" size="icon-sm" onClick={() => { setCreating(false); setDraft(rule); }} aria-label="Edit rule">
                      <Pencil className="h-4 w-4" />
                    </Button>
                    <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-destructive" onClick={() => setToDelete(rule)} aria-label="Delete rule">
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </div>
                </CardContent>
              </Card>
            );
          })}
        </div>
      )}

      <RoutingDialog
        draft={draft}
        creating={creating}
        flows={flows}
        groups={groups}
        myExt={myExt}
        onClose={() => setDraft(null)}
        onSaved={async () => {
          setDraft(null);
          await load();
        }}
      />

      <ConfirmDialog
        open={!!toDelete}
        title="Delete this routing rule?"
        description="Calls will fall back to default routing. This can't be undone."
        confirmLabel="Delete rule"
        busy={deleting}
        onCancel={() => setToDelete(null)}
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}

function RoutingDialog({
  draft,
  creating,
  flows,
  groups,
  myExt,
  onClose,
  onSaved,
}: {
  draft: GoRoutingRule | null;
  creating: boolean;
  flows: IvrFlowSummary[];
  groups: GoRingGroup[];
  myExt: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [matchType, setMatchType] = useState<GoRoutingMatchType>("all");
  const [matchNumber, setMatchNumber] = useState("");
  const [destinationType, setDestinationType] = useState<DestKind>("ivr");
  const [destinationValue, setDestinationValue] = useState("");
  const [priority, setPriority] = useState(100);
  const [callerMatch, setCallerMatch] = useState("");
  const [timeMatch, setTimeMatch] = useState<GoRoutingTimeMatch>("");
  const [days, setDays] = useState<number[]>([1, 2, 3, 4, 5]);
  const [startMinute, setStartMinute] = useState(540);
  const [endMinute, setEndMinute] = useState(1020);
  const [enabled, setEnabled] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!draft) return;
    setMatchType(draft.matchType);
    setMatchNumber(draft.matchNumber ?? "");
    setDestinationType(draft.destinationType);
    setDestinationValue(draft.destinationValue ?? "");
    setPriority(draft.priority ?? 100);
    setCallerMatch(parseCallers(draft.callerMatch ?? "").join(", "));
    setTimeMatch(draft.timeMatch ?? "");
    const d = parseDays(draft.days ?? "");
    setDays(draft.timeMatch === "window" ? d : d.length ? d : [1, 2, 3, 4, 5]);
    setStartMinute(draft.timeMatch === "window" ? draft.startMinute : 540);
    setEndMinute(draft.timeMatch === "window" ? draft.endMinute : 1020);
    setEnabled(draft.enabled);
    setError("");
  }, [draft]);

  const callers = parseCallers(callerMatch);
  const callerErr = callers.some((c) => !CALLER_TOKEN_RE.test(c))
    ? 'Use numbers, prefixes ending in "*", or "anonymous"'
    : undefined;
  const priorityErr = priority < 0 || priority > 1000 || !Number.isInteger(priority) ? "0-1000" : undefined;
  const legacy = destinationType === "ai_agent";
  const needsValue = destinationType !== "voicemail";
  const valid =
    !legacy &&
    !callerErr &&
    !priorityErr &&
    (timeMatch !== "window" || days.length > 0) &&
    (matchType === "all" || matchNumber.trim() !== "") &&
    (!needsValue || destinationValue.trim() !== "");

  const toggleDay = (d: number) =>
    setDays((cur) => (cur.includes(d) ? cur.filter((x) => x !== d) : [...cur, d].sort((a, b) => a - b)));

  const handleSave = async () => {
    if (!draft || saving || !valid || legacy) return;
    setSaving(true);
    setError("");
    const isWindow = timeMatch === "window";
    const payload: GoRoutingRuleInput = {
      matchType,
      matchNumber: matchType === "number" ? matchNumber.trim() : "",
      destinationType: destinationType as GoRoutingDestinationType,
      destinationValue: needsValue ? destinationValue.trim() : "",
      priority,
      callerMatch: callers.map((c) => (c.toLowerCase() === "anonymous" ? "anonymous" : c)).join(","),
      timeMatch,
      days: isWindow ? days.join(",") : "",
      startMinute: isWindow ? startMinute : 0,
      endMinute: isWindow ? endMinute : 0,
      enabled,
    };
    try {
      if (creating) await goApi.routing.create(payload);
      else await goApi.routing.update(draft.id, payload);
      onSaved();
    } catch (err) {
      setError(errMessage(err, "Couldn't save the rule."));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={!!draft} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{creating ? "New routing rule" : "Edit routing rule"}</DialogTitle>
          <DialogDescription>Choose which inbound calls to match and where to route them.</DialogDescription>
        </DialogHeader>
        <div className="grid gap-4 py-1">
          <div className="grid gap-4 sm:grid-cols-2">
            <SelectField
              label="Match"
              value={matchType}
              options={[
                { value: "all", label: "All inbound calls" },
                { value: "number", label: "A specific dialed number" },
              ]}
              onChange={(v) => setMatchType(v as GoRoutingMatchType)}
            />
            <NumberField label="Priority" value={priority} min={0} max={1000} hint="0-1000, lower is tried first" onChange={setPriority} />
          </div>
          <p className="-mt-2 text-[11px] text-muted-foreground/80">
            {matchType === "all"
              ? `Applies to all calls reaching extension ${myExt || "yours"}.`
              : "Applies only when this DID is dialed. Number rules are always tried before catch-all ones."}
          </p>

          {matchType === "number" && (
            <FormField label="Dialed number" hint="e.g. 6000 or an assigned DID">
              <Input value={matchNumber} maxLength={40} placeholder="6000" className="font-mono" onChange={(e) => setMatchNumber(e.target.value)} />
            </FormField>
          )}

          <FormField
            label="Callers"
            error={callerErr}
            hint='Comma-separated numbers, prefixes ending in "*" (e.g. 98*), or "anonymous". Blank matches any caller.'
          >
            <Input value={callerMatch} maxLength={500} placeholder="98*, +15551234567, anonymous" className="font-mono" onChange={(e) => setCallerMatch(e.target.value)} />
          </FormField>

          <SelectField
            label="Time"
            value={timeMatch || "any"}
            hint={
              timeMatch === "open" || timeMatch === "closed"
                ? "Uses the company business hours."
                : timeMatch === "window"
                  ? "Times are in the business timezone. An end before the start runs past midnight; equal times mean the whole day."
                  : undefined
            }
            options={TIME_OPTIONS}
            onChange={(v) => setTimeMatch((v === "any" ? "" : v) as GoRoutingTimeMatch)}
          />

          {timeMatch === "window" && (
            <div className="space-y-3 rounded-lg border border-border/50 p-3">
              <div className="flex flex-wrap gap-1.5">
                {DAY_LABELS.map((label, d) => (
                  <Button
                    key={label}
                    type="button"
                    size="sm"
                    variant={days.includes(d) ? "default" : "outline"}
                    className="h-7 w-11 px-0 text-xs"
                    aria-pressed={days.includes(d)}
                    onClick={() => toggleDay(d)}
                  >
                    {label}
                  </Button>
                ))}
              </div>
              {days.length === 0 && <p className="text-[11px] text-destructive">Pick at least one day</p>}
              <div className="flex items-center gap-2">
                <Input
                  type="time"
                  className="w-28"
                  value={minutesToTime(startMinute)}
                  onChange={(e) => {
                    const m = timeToMinutes(e.target.value);
                    if (Number.isFinite(m)) setStartMinute(m);
                  }}
                />
                <span className="text-sm text-muted-foreground">to</span>
                <Input
                  type="time"
                  className="w-28"
                  value={minutesToTime(endMinute)}
                  onChange={(e) => {
                    const m = timeToMinutes(e.target.value);
                    if (Number.isFinite(m)) setEndMinute(m);
                  }}
                />
              </div>
            </div>
          )}

          <SelectField
            label="Destination"
            value={legacy ? undefined : destinationType}
            placeholder={legacy ? "Choose a new destination" : undefined}
            options={[
              { value: "ivr", label: "IVR flow" },
              { value: "extension", label: "Internal extension" },
              { value: "ring_group", label: "Ring group" },
              { value: "pstn", label: "PSTN number" },
              { value: "voicemail", label: "Voicemail" },
            ]}
            onChange={(v) => {
              setDestinationType(v as GoRoutingDestinationType);
              setDestinationValue("");
            }}
          />

          {legacy && (
            <InfoBanner tone="warning">
              This rule routes to an AI agent, which is no longer supported. Pick a new destination to save it.
            </InfoBanner>
          )}

          {destinationType === "ivr" && (
            <SelectField
              label="IVR flow"
              value={destinationValue}
              disabled={flows.length === 0}
              placeholder={flows.length === 0 ? "Create an IVR flow first" : "Select an IVR flow"}
              options={flows.map((f) => ({ value: f.extension, label: `${f.name} (${f.extension})` }))}
              onChange={setDestinationValue}
            />
          )}

          {destinationType === "ring_group" && (
            <SelectField
              label="Ring group"
              value={destinationValue}
              disabled={groups.length === 0}
              placeholder={groups.length === 0 ? "No ring groups yet" : "Select a ring group"}
              options={groups.map((g) => ({ value: g.extension, label: `${g.name} (${g.extension})${g.enabled ? "" : " · disabled"}` }))}
              onChange={setDestinationValue}
            />
          )}

          {destinationType === "extension" && (
            <FormField label="Extension">
              <Input value={destinationValue} maxLength={40} placeholder="1002" className="font-mono" onChange={(e) => setDestinationValue(e.target.value)} />
            </FormField>
          )}

          {destinationType === "pstn" && (
            <FormField label="PSTN number">
              <Input value={destinationValue} maxLength={40} placeholder="+15551234567" className="font-mono" onChange={(e) => setDestinationValue(e.target.value)} />
            </FormField>
          )}

          {destinationType === "voicemail" && (
            <InfoBanner tone="info">Matching callers are sent straight to your voicemail box.</InfoBanner>
          )}

          <div className="rounded-lg border border-border/50 px-3 py-1.5">
            <ToggleRow label="Rule enabled" hint="Disabled rules fall back to default routing." checked={enabled} onChange={setEnabled} />
          </div>

          {error && <InfoBanner tone="danger">{error}</InfoBanner>}
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={onClose} disabled={saving}>Cancel</Button>
          <Button onClick={() => void handleSave()} disabled={saving || !valid}>
            {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
            {creating ? "Create rule" : "Save"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
