"use client";

import { useEffect, useState } from "react";
import { Users, Plus, Pencil, Trash2, Save, Loader2, ArrowUp, ArrowDown, X } from "lucide-react";
import { Card, CardContent } from "@/components/ui/card";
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
  SelectField,
  StatusBadge,
  ToggleRow,
} from "../../components/ui/saas-kit";
import { EmptyState } from "../../components/ui/EmptyState";
import {
  goApi,
  type GoQueue,
  type GoRingGroup,
  type GoRingGroupInput,
  type GoRingGroupNoAnswer,
  type GoRingGroupStrategy,
  type UserResponse,
} from "../../lib/go-api";
import type { IvrFlowSummary } from "../ivr/ivr.types";

const STRATEGY_LABELS: Record<GoRingGroupStrategy, string> = {
  simultaneous: "Ring all at once",
  sequential: "One after another",
};

const NO_ANSWER_LABELS: Record<GoRingGroupNoAnswer, string> = {
  "": "Hang up",
  extension: "Extension",
  voicemail: "Voicemail",
  queue: "Queue",
  ivr: "IVR flow",
};

const EXT_RE = /^\d{4,7}$/;
const MEMBER_RE = /^(\d{4,7}|\+?\d{7,15})$/;
const MAX_MEMBERS = 20;

function errMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

function describeNoAnswer(g: GoRingGroup): string {
  if (!g.noAnswerType) return "Hang up on no answer";
  return `No answer → ${NO_ANSWER_LABELS[g.noAnswerType]}${g.noAnswerTarget ? ` ${g.noAnswerTarget}` : ""}`;
}

export function RingGroupsView({ users }: { users: UserResponse[] }) {
  const [groups, setGroups] = useState<GoRingGroup[] | null>(null);
  const [queues, setQueues] = useState<GoQueue[]>([]);
  const [flows, setFlows] = useState<IvrFlowSummary[]>([]);
  const [loadErr, setLoadErr] = useState("");
  const [actionErr, setActionErr] = useState("");
  const [draft, setDraft] = useState<GoRingGroup | null>(null);
  const [creating, setCreating] = useState(false);
  const [toDelete, setToDelete] = useState<GoRingGroup | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = async () => {
    try {
      const [list, queueList, flowList] = await Promise.all([
        goApi.ringGroups.list(),
        goApi.queues.list().catch(() => [] as GoQueue[]),
        goApi.ivr.listFlows().catch(() => [] as IvrFlowSummary[]),
      ]);
      setGroups(list ?? []);
      setQueues(queueList ?? []);
      setFlows(flowList);
      setLoadErr("");
    } catch (err) {
      setLoadErr(errMessage(err, "Couldn't load ring groups."));
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const openCreate = () => {
    setCreating(true);
    setDraft({
      id: 0,
      extension: "",
      name: "",
      strategy: "simultaneous",
      members: [],
      ringSecs: 0,
      noAnswerType: "",
      noAnswerTarget: "",
      enabled: true,
      createdAt: "",
      updatedAt: "",
    });
  };

  const toggleEnabled = async (g: GoRingGroup) => {
    setActionErr("");
    try {
      await goApi.ringGroups.update(g.id, { enabled: !g.enabled });
      await load();
    } catch (err) {
      setActionErr(errMessage(err, "Couldn't update the ring group."));
    }
  };

  const handleDelete = async () => {
    if (!toDelete) return;
    setDeleting(true);
    setActionErr("");
    try {
      await goApi.ringGroups.remove(toDelete.id);
      setToDelete(null);
      await load();
    } catch (err) {
      setToDelete(null);
      setActionErr(errMessage(err, "Couldn't delete the ring group."));
    } finally {
      setDeleting(false);
    }
  };

  if (loadErr && groups === null) {
    return <InfoBanner tone="danger">{loadErr}</InfoBanner>;
  }

  return (
    <div className="space-y-4">
      <div className="flex justify-end">
        <Button onClick={openCreate}>
          <Plus className="h-4 w-4" /> New ring group
        </Button>
      </div>

      {actionErr && <InfoBanner tone="danger">{actionErr}</InfoBanner>}

      {groups === null ? (
        <div className="space-y-2">
          <Skeleton className="h-20 w-full rounded-xl" />
          <Skeleton className="h-20 w-full rounded-xl" />
        </div>
      ) : groups.length === 0 ? (
        <EmptyState
          icon={<Users className="h-5 w-5" />}
          title="No ring groups yet"
          description="Ring several extensions or phones from one number, at once or in turn."
          action={
            <Button onClick={openCreate}>
              <Plus className="h-4 w-4" /> Create first ring group
            </Button>
          }
        />
      ) : (
        <div className="grid gap-3">
          {groups.map((g) => (
            <Card key={g.id} className="border-border/60 bg-card/70">
              <CardContent className="flex flex-wrap items-center justify-between gap-3 p-4">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <Users className="h-4 w-4 shrink-0 text-primary" />
                    <span className="truncate font-semibold">{g.name}</span>
                    <span className="font-mono text-xs text-muted-foreground">{g.extension}</span>
                    <StatusBadge label={g.enabled ? "Active" : "Disabled"} tone={g.enabled ? "success" : "neutral"} dot={g.enabled} />
                  </div>
                  <p className="mt-1 text-xs text-muted-foreground">
                    {STRATEGY_LABELS[g.strategy] ?? g.strategy} ·{" "}
                    {(g.members ?? []).length === 0
                      ? "no members"
                      : `${g.members.length} member${g.members.length === 1 ? "" : "s"}: ${g.members.join(", ")}`}{" "}
                    · {g.ringSecs || 20}s · {describeNoAnswer(g)}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <Switch checked={g.enabled} onCheckedChange={() => void toggleEnabled(g)} aria-label="Toggle ring group" />
                  <Button variant="ghost" size="icon-sm" onClick={() => { setCreating(false); setDraft(g); }} aria-label="Edit ring group">
                    <Pencil className="h-4 w-4" />
                  </Button>
                  <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-destructive" onClick={() => setToDelete(g)} aria-label="Delete ring group">
                    <Trash2 className="h-4 w-4" />
                  </Button>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      <RingGroupDialog
        draft={draft}
        creating={creating}
        queues={queues}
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
        title={`Delete ring group "${toDelete?.name ?? ""}"?`}
        description="Its number stops working, and routing rules pointing at it will fail. This can't be undone."
        confirmLabel="Delete ring group"
        busy={deleting}
        onCancel={() => setToDelete(null)}
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}

function RingGroupDialog({
  draft,
  creating,
  queues,
  flows,
  users,
  onClose,
  onSaved,
}: {
  draft: GoRingGroup | null;
  creating: boolean;
  queues: GoQueue[];
  flows: IvrFlowSummary[];
  users: UserResponse[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [extension, setExtension] = useState("");
  const [name, setName] = useState("");
  const [strategy, setStrategy] = useState<GoRingGroupStrategy>("simultaneous");
  const [members, setMembers] = useState<string[]>([]);
  const [newMember, setNewMember] = useState("");
  const [ringSecs, setRingSecs] = useState(0);
  const [noAnswerType, setNoAnswerType] = useState<GoRingGroupNoAnswer>("");
  const [noAnswerTarget, setNoAnswerTarget] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!draft) return;
    setExtension(draft.extension);
    setName(draft.name);
    setStrategy(draft.strategy || "simultaneous");
    setMembers(draft.members ?? []);
    setNewMember("");
    setRingSecs(draft.ringSecs ?? 0);
    setNoAnswerType(draft.noAnswerType ?? "");
    setNoAnswerTarget(draft.noAnswerTarget ?? "");
    setEnabled(draft.enabled);
    setError("");
  }, [draft]);

  const userName = (ext: string) => users.find((u) => u.extension === ext)?.name;

  const candidate = newMember.trim();
  const memberErr =
    candidate && !MEMBER_RE.test(candidate)
      ? "4-7 digit extension or 7-15 digit phone number"
      : candidate && members.includes(candidate)
        ? "Already in the list"
        : undefined;

  const addMember = () => {
    if (!candidate || memberErr || members.length >= MAX_MEMBERS) return;
    setMembers([...members, candidate]);
    setNewMember("");
  };
  const moveMember = (i: number, dir: -1 | 1) => {
    const j = i + dir;
    if (j < 0 || j >= members.length) return;
    const next = [...members];
    [next[i], next[j]] = [next[j], next[i]];
    setMembers(next);
  };
  const removeMember = (i: number) => setMembers(members.filter((_, idx) => idx !== i));

  const extErr = extension && !EXT_RE.test(extension) ? "4-7 digits" : undefined;
  const ringErr = ringSecs !== 0 && (ringSecs < 5 || ringSecs > 120) ? "0 or 5-120" : undefined;
  const needsTarget = noAnswerType !== "";
  const valid =
    EXT_RE.test(extension) &&
    name.trim() !== "" &&
    !ringErr &&
    (!needsTarget || noAnswerTarget.trim() !== "");

  const handleSave = async () => {
    if (!draft || saving || !valid) return;
    setSaving(true);
    setError("");
    const payload: GoRingGroupInput = {
      extension,
      name: name.trim(),
      strategy,
      members,
      ringSecs,
      noAnswerType,
      noAnswerTarget: needsTarget ? noAnswerTarget.trim() : "",
      enabled,
    };
    try {
      if (creating) await goApi.ringGroups.create(payload);
      else await goApi.ringGroups.update(draft.id, payload);
      onSaved();
    } catch (err) {
      setError(errMessage(err, "Couldn't save the ring group."));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={!!draft} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{creating ? "New ring group" : `Edit ${draft?.name ?? "ring group"}`}</DialogTitle>
          <DialogDescription>Who rings when this number is called, and where unanswered calls go.</DialogDescription>
        </DialogHeader>

        <div className="grid gap-4 py-1">
          <div className="grid gap-4 sm:grid-cols-2">
            <FormField label="Number" error={extErr} hint="4-7 digits, dialable like an extension">
              <Input
                value={extension}
                maxLength={7}
                inputMode="numeric"
                placeholder="7000"
                className="font-mono"
                onChange={(e) => setExtension(e.target.value.replace(/\D/g, ""))}
              />
            </FormField>
            <FormField label="Name">
              <Input value={name} maxLength={80} placeholder="Sales" onChange={(e) => setName(e.target.value)} />
            </FormField>
            <SelectField
              label="Strategy"
              value={strategy}
              options={(Object.keys(STRATEGY_LABELS) as GoRingGroupStrategy[]).map((s) => ({ value: s, label: STRATEGY_LABELS[s] }))}
              onChange={(v) => setStrategy(v as GoRingGroupStrategy)}
            />
            <FormField
              label={strategy === "sequential" ? "Ring time per member (s)" : "Ring time (s)"}
              error={ringErr}
              hint="0 = 20s; else 5-120"
            >
              <Input
                type="number"
                value={ringSecs}
                min={0}
                max={120}
                className="text-sm tabular-nums"
                onChange={(e) => setRingSecs(Number(e.target.value))}
              />
            </FormField>
          </div>

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-foreground/80">Members</span>
              <span className="text-[11px] text-muted-foreground">
                {members.length}/{MAX_MEMBERS} · order is the ring order for one-after-another
              </span>
            </div>
            {members.length === 0 && <p className="text-xs text-muted-foreground">No members yet.</p>}
            {members.map((m, i) => (
              <div key={m} className="flex items-center gap-2 rounded-lg border border-border/50 p-2">
                <span className="w-5 text-center font-mono text-xs text-muted-foreground">{i + 1}</span>
                <span className="min-w-24 font-mono text-sm">{m}</span>
                <span className="flex-1 truncate text-xs text-muted-foreground">
                  {userName(m) ?? (EXT_RE.test(m) ? "" : "Phone number")}
                </span>
                <div className="flex items-center">
                  <Button variant="ghost" size="icon-sm" disabled={i === 0} onClick={() => moveMember(i, -1)} aria-label="Move up">
                    <ArrowUp className="h-3.5 w-3.5" />
                  </Button>
                  <Button variant="ghost" size="icon-sm" disabled={i === members.length - 1} onClick={() => moveMember(i, 1)} aria-label="Move down">
                    <ArrowDown className="h-3.5 w-3.5" />
                  </Button>
                  <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-destructive" onClick={() => removeMember(i)} aria-label="Remove member">
                    <X className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>
            ))}
            <div className="flex items-start gap-2">
              <div className="max-w-60 flex-1">
                <Input
                  value={newMember}
                  list="ring-group-directory"
                  placeholder="Extension or phone number"
                  className="h-8 font-mono text-sm"
                  disabled={members.length >= MAX_MEMBERS}
                  onChange={(e) => setNewMember(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      addMember();
                    }
                  }}
                />
                {memberErr && <p className="mt-1 text-[11px] text-destructive">{memberErr}</p>}
              </div>
              <datalist id="ring-group-directory">
                {users
                  .filter((u) => !members.includes(u.extension))
                  .map((u) => (
                    <option key={u.extension} value={u.extension}>
                      {u.name}
                    </option>
                  ))}
              </datalist>
              <Button variant="outline" size="sm" onClick={addMember} disabled={!candidate || !!memberErr || members.length >= MAX_MEMBERS}>
                <Plus className="h-3.5 w-3.5" /> Add member
              </Button>
            </div>
            <p className="text-[11px] text-muted-foreground">
              Phone numbers ring through the SIP trunk. Calls that come in from the PSTN trunk never ring phone-number members; only extensions ring for those.
            </p>
          </div>

          <div className="grid gap-4 sm:grid-cols-2">
            <SelectField
              label="If nobody answers"
              value={noAnswerType || "none"}
              options={(Object.keys(NO_ANSWER_LABELS) as GoRingGroupNoAnswer[]).map((t) => ({ value: t || "none", label: NO_ANSWER_LABELS[t] }))}
              onChange={(v) => {
                setNoAnswerType((v === "none" ? "" : v) as GoRingGroupNoAnswer);
                setNoAnswerTarget("");
              }}
            />
            {noAnswerType === "extension" && (
              <FormField label="Extension">
                <Input value={noAnswerTarget} placeholder="1002" className="font-mono" onChange={(e) => setNoAnswerTarget(e.target.value)} />
              </FormField>
            )}
            {noAnswerType === "voicemail" && (
              <FormField label="Mailbox extension">
                <Input value={noAnswerTarget} placeholder="1001" className="font-mono" onChange={(e) => setNoAnswerTarget(e.target.value)} />
              </FormField>
            )}
            {noAnswerType === "queue" && (
              <SelectField
                label="Queue"
                value={noAnswerTarget}
                disabled={queues.length === 0}
                placeholder={queues.length === 0 ? "No queues yet" : "Select queue"}
                options={queues.map((q) => ({ value: q.slug, label: `${q.name} (${q.slug})` }))}
                onChange={setNoAnswerTarget}
              />
            )}
            {noAnswerType === "ivr" &&
              (flows.length > 0 ? (
                <SelectField
                  label="IVR flow"
                  value={noAnswerTarget}
                  placeholder="Select an IVR flow"
                  options={flows.map((f) => ({ value: f.extension, label: `${f.name} (${f.extension})` }))}
                  onChange={setNoAnswerTarget}
                />
              ) : (
                <FormField label="IVR flow entry extension">
                  <Input value={noAnswerTarget} placeholder="6000" className="font-mono" onChange={(e) => setNoAnswerTarget(e.target.value)} />
                </FormField>
              ))}
          </div>

          <div className="rounded-lg border border-border/50 px-3 py-1.5">
            <ToggleRow label="Ring group enabled" checked={enabled} onChange={setEnabled} />
          </div>

          {error && <InfoBanner tone="danger">{error}</InfoBanner>}
        </div>

        <DialogFooter>
          <Button variant="ghost" onClick={onClose} disabled={saving}>Cancel</Button>
          <Button onClick={() => void handleSave()} disabled={saving || !valid}>
            {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
            {creating ? "Create ring group" : "Save"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
