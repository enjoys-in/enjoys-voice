"use client";

import { useEffect, useState } from "react";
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
} from "lucide-react";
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
  PageHeader,
  SelectField,
  StatusBadge,
  ToggleRow,
} from "../../components/ui/saas-kit";
import { EmptyState } from "../../components/ui/EmptyState";
import {
  goApi,
  type GoRoutingRule,
  type GoRoutingRuleInput,
  type GoRoutingMatchType,
  type GoRoutingDestinationType,
  type GoAiAgent,
} from "../../lib/go-api";
import type { IvrFlowSummary } from "../ivr/ivr.types";
import { useAuthStore } from "../../stores";

const DEST_META: Record<GoRoutingDestinationType, { label: string; icon: typeof Workflow }> = {
  ivr: { label: "IVR flow", icon: Workflow },
  extension: { label: "Extension", icon: PhoneCall },
  pstn: { label: "PSTN number", icon: PhoneOutgoing },
  voicemail: { label: "Voicemail", icon: Voicemail },
  ai_agent: { label: "AI agent", icon: Bot },
};

function describeDestination(rule: GoRoutingRule, flows: IvrFlowSummary[], agents: GoAiAgent[]): string {
  if (rule.destinationType === "voicemail") return "";
  if (rule.destinationType === "ivr") {
    const flow = flows.find((f) => f.extension === rule.destinationValue);
    return flow ? ` · ${flow.name} (${flow.extension})` : ` · ${rule.destinationValue}`;
  }
  if (rule.destinationType === "ai_agent") {
    const agent = agents.find((a) => String(a.id) === rule.destinationValue);
    return agent ? ` · ${agent.name}` : ` · #${rule.destinationValue}`;
  }
  return ` · ${rule.destinationValue}`;
}

export function RoutingTab() {
  const myExt = useAuthStore((s) => s.user?.extension) ?? "";
  const [rules, setRules] = useState<GoRoutingRule[] | null>(null);
  const [flows, setFlows] = useState<IvrFlowSummary[]>([]);
  const [agents, setAgents] = useState<GoAiAgent[]>([]);
  const [loadErr, setLoadErr] = useState(false);
  const [draft, setDraft] = useState<GoRoutingRule | null>(null);
  const [creating, setCreating] = useState(false);
  const [toDelete, setToDelete] = useState<GoRoutingRule | null>(null);

  const load = async () => {
    try {
      const [list, flowList, agentList] = await Promise.all([
        goApi.routing.list(),
        goApi.ivr.listFlows().catch(() => [] as IvrFlowSummary[]),
        goApi.aiAgents.list().catch(() => [] as GoAiAgent[]),
      ]);
      setRules(list);
      setFlows(flowList);
      setAgents(agentList);
    } catch {
      setLoadErr(true);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const openCreate = () => {
    setCreating(true);
    setDraft({
      id: 0,
      ownerExtension: myExt,
      matchType: "all",
      matchNumber: "",
      destinationType: "ivr",
      destinationValue: "",
      enabled: true,
      createdAt: "",
      updatedAt: "",
    });
  };

  const toggleEnabled = async (rule: GoRoutingRule) => {
    await goApi.routing.update(rule.id, { enabled: !rule.enabled });
    await load();
  };

  const handleDelete = async () => {
    if (!toDelete) return;
    const id = toDelete.id;
    setToDelete(null);
    await goApi.routing.remove(id);
    await load();
  };

  if (loadErr) {
    return (
      <div className="space-y-4">
        <PageHeader icon={Waypoints} title="Call Routing" />
        <InfoBanner tone="danger">Couldn&apos;t load your routing rules. Please try again.</InfoBanner>
      </div>
    );
  }

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Waypoints}
        title="Inbound Call Routing"
        description="Bind DIDs or all inbound calls directly to your IVR menus, extensions, PSTN numbers, or AI agents."
        actions={
          <Button onClick={openCreate}>
            <Plus className="h-4 w-4" /> Add rule
          </Button>
        }
      />

      {rules === null ? (
        <div className="space-y-2">
          <Skeleton className="h-20 w-full rounded-xl" />
          <Skeleton className="h-20 w-full rounded-xl" />
        </div>
      ) : rules.length === 0 ? (
        <EmptyState
          icon={<Waypoints className="h-5 w-5" />}
          title="No routing rules yet"
          description="Route inbound calls into an IVR flow, another extension, PSTN, or voicemail."
          action={
            <Button onClick={openCreate}>
              <Plus className="h-4 w-4" /> Add first rule
            </Button>
          }
        />
      ) : (
        <div className="grid gap-3">
          {rules.map((rule) => {
            const meta = DEST_META[rule.destinationType];
            const DestIcon = meta.icon;
            return (
              <Card key={rule.id} className="border-border/60 bg-card/70">
                <CardContent className="flex flex-wrap items-center justify-between gap-3 p-4">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <Waypoints className="h-4 w-4 shrink-0 text-primary" />
                      <span className="truncate font-semibold">
                        {rule.matchType === "all" ? "All inbound calls" : `Calls to ${rule.matchNumber}`}
                      </span>
                      <StatusBadge
                        label={rule.enabled ? "Active" : "Paused"}
                        tone={rule.enabled ? "success" : "neutral"}
                        dot={rule.enabled}
                      />
                    </div>
                    <p className="mt-1 flex items-center gap-1.5 text-xs text-muted-foreground">
                      <DestIcon className="h-3.5 w-3.5 shrink-0" />
                      <span>
                        {meta.label}
                        {describeDestination(rule, flows, agents)}
                      </span>
                    </p>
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
        agents={agents}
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
  agents,
  myExt,
  onClose,
  onSaved,
}: {
  draft: GoRoutingRule | null;
  creating: boolean;
  flows: IvrFlowSummary[];
  agents: GoAiAgent[];
  myExt: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [matchType, setMatchType] = useState<GoRoutingMatchType>("all");
  const [matchNumber, setMatchNumber] = useState("");
  const [destinationType, setDestinationType] = useState<GoRoutingDestinationType>("ivr");
  const [destinationValue, setDestinationValue] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!draft) return;
    setMatchType(draft.matchType);
    setMatchNumber(draft.matchNumber ?? "");
    setDestinationType(draft.destinationType);
    setDestinationValue(draft.destinationValue ?? "");
    setEnabled(draft.enabled);
  }, [draft]);

  const needsValue = destinationType !== "voicemail";
  const valid =
    (matchType === "all" || matchNumber.trim() !== "") &&
    (!needsValue || destinationValue.trim() !== "");

  const handleSave = async () => {
    if (!draft || saving || !valid) return;
    setSaving(true);
    const payload: GoRoutingRuleInput = {
      matchType,
      matchNumber: matchType === "number" ? matchNumber.trim() : "",
      destinationType,
      destinationValue: needsValue ? destinationValue.trim() : "",
      enabled,
    };
    try {
      if (creating) await goApi.routing.create(payload);
      else await goApi.routing.update(draft.id, payload);
      onSaved();
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={!!draft} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{creating ? "New routing rule" : "Edit routing rule"}</DialogTitle>
          <DialogDescription>Choose which inbound calls to match and where to route them.</DialogDescription>
        </DialogHeader>
        <div className="grid gap-4 py-1">
          <SelectField
            label="Match"
            value={matchType}
            hint={matchType === "all" ? `Applies to all calls reaching extension ${myExt || "yours"}.` : "Applies only when this DID is dialed."}
            options={[
              { value: "all", label: "All inbound calls" },
              { value: "number", label: "A specific dialed number" },
            ]}
            onChange={(v) => setMatchType(v as GoRoutingMatchType)}
          />

          {matchType === "number" && (
            <FormField label="Dialed number" hint="e.g. 6000 or an assigned DID">
              <Input value={matchNumber} maxLength={40} placeholder="6000" className="font-mono" onChange={(e) => setMatchNumber(e.target.value)} />
            </FormField>
          )}

          <SelectField
            label="Destination"
            value={destinationType}
            options={[
              { value: "ivr", label: "IVR flow" },
              { value: "extension", label: "Internal extension" },
              { value: "pstn", label: "PSTN number" },
              { value: "voicemail", label: "Voicemail" },
              { value: "ai_agent", label: "AI agent" },
            ]}
            onChange={(v) => {
              setDestinationType(v as GoRoutingDestinationType);
              setDestinationValue("");
            }}
          />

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

          {destinationType === "ai_agent" && (
            <SelectField
              label="AI agent"
              value={destinationValue}
              disabled={agents.length === 0}
              placeholder={agents.length === 0 ? "Create an AI agent first" : "Select an AI agent"}
              options={agents.map((a) => ({ value: String(a.id), label: a.name }))}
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
