/**
 * Right inspector — concise property editor for the selected IVR block.
 */
"use client";

import { useEffect, useState } from "react";
import { Trash2, Plus, SlidersHorizontal } from "lucide-react";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  FormField,
  InfoBanner,
  NumberField,
  SelectField,
  ToggleRow,
} from "@/app/components/ui/saas-kit";
import { cn } from "@/lib/utils";
import { goApi, type GoConnector, type GoAiAgent, type GoQueue } from "../../../lib/go-api";
import { useBuilderStore } from "../store/builder.store";
import { ivrApi } from "../ivr.api";
import { NODE_META, OPERATOR_LABELS, VARIABLE_LABELS } from "../ivr.constants";
import {
  CONDITION_OPERATORS,
  CONDITION_VARIABLES,
  DTMF_DIGITS,
  emptyPrompt,
  type ConditionOperator,
  type ConditionVariable,
  type CollectNodeData,
  type DtmfDigit,
  type EmailNodeData,
  type GotoFlowNodeData,
  type IvrFlowSummary,
  type IvrNode,
  type MeetingJoinNodeData,
  type QueueNodeData,
  type SetVariableNodeData,
  type VariableAssignment,
  type WebhookNodeData,
} from "../ivr.types";
import { PromptEditor } from "./PromptEditor";

export function NodeInspector() {
  const node = useBuilderStore((s) => s.nodes.find((n) => n.id === s.selectedNodeId) ?? null);
  const updateNodeData = useBuilderStore((s) => s.updateNodeData);
  const removeNode = useBuilderStore((s) => s.removeNode);
  const addMenuOption = useBuilderStore((s) => s.addMenuOption);
  const updateMenuOption = useBuilderStore((s) => s.updateMenuOption);
  const removeMenuOption = useBuilderStore((s) => s.removeMenuOption);
  const readOnly = useBuilderStore((s) => s.readOnly);

  if (!node) {
    return (
      <aside className="flex w-80 shrink-0 flex-col items-center justify-center border-l border-border/60 bg-sidebar/50 p-6 text-center">
        <span className="mb-2.5 flex h-10 w-10 items-center justify-center rounded-xl bg-muted/60 text-muted-foreground">
          <SlidersHorizontal className="h-4 w-4" />
        </span>
        <p className="text-sm font-medium">No block selected</p>
        <p className="mt-1 text-xs text-muted-foreground">
          Click any block on the canvas to configure its prompt, DTMF keys, or routing.
        </p>
      </aside>
    );
  }

  const meta = NODE_META[node.data.kind];
  const Icon = meta.icon;

  return (
    <aside className="flex w-80 shrink-0 flex-col border-l border-border/60 bg-sidebar/60">
      <div className="flex items-center gap-2 border-b border-border/60 px-3.5 py-2.5">
        <span className="flex h-6 w-6 items-center justify-center rounded-md bg-muted/70">
          <Icon className={cn("h-3.5 w-3.5", meta.accent.split(" ")[0])} />
        </span>
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm font-semibold">{meta.title}</p>
        </div>
        {node.data.kind !== "start" && !readOnly && (
          <Button
            variant="ghost"
            size="icon-sm"
            className="text-muted-foreground hover:text-destructive"
            onClick={() => removeNode(node.id)}
            title="Delete block"
          >
            <Trash2 className="h-4 w-4" />
          </Button>
        )}
      </div>

      <fieldset disabled={readOnly} className="min-w-0 flex-1 space-y-4 overflow-y-auto p-4">
        <FormField label="Block label">
          <Input
            value={node.data.label}
            onChange={(e) => updateNodeData(node.id, { label: e.target.value })}
            className="text-sm"
          />
        </FormField>

        <NodeFields
          node={node}
          updateNodeData={updateNodeData}
          addMenuOption={addMenuOption}
          updateMenuOption={updateMenuOption}
          removeMenuOption={removeMenuOption}
        />
      </fieldset>
    </aside>
  );
}

function NodeFields({
  node,
  updateNodeData,
  addMenuOption,
  updateMenuOption,
  removeMenuOption,
}: {
  node: IvrNode;
  updateNodeData: (id: string, patch: Record<string, unknown>) => void;
  addMenuOption: (nodeId: string, digit: DtmfDigit) => void;
  updateMenuOption: (
    nodeId: string,
    optionId: string,
    patch: Partial<{ digit: DtmfDigit; label: string }>,
  ) => void;
  removeMenuOption: (nodeId: string, optionId: string) => void;
}) {
  const data = node.data;
  const patch = (next: Record<string, unknown>) => updateNodeData(node.id, next);

  switch (data.kind) {
    case "start":
      return (
        <>
          <FormField label="Entry extension (DID)">
            <Input
              value={data.extension}
              placeholder="e.g. 6000"
              onChange={(e) => patch({ extension: e.target.value })}
              className="font-mono text-sm"
            />
          </FormField>
          <PromptEditor label="Welcome greeting" value={data.greeting} onChange={(greeting) => patch({ greeting })} />
        </>
      );

    case "menu": {
      const used = new Set(data.options.map((o) => o.digit));
      const nextDigit = DTMF_DIGITS.find((d) => !used.has(d)) ?? "0";
      return (
        <>
          <PromptEditor label="Menu prompt" value={data.prompt} onChange={(prompt) => patch({ prompt })} />
          <div className="grid grid-cols-2 gap-3">
            <NumberField label="Retries" value={data.tries} min={1} max={5} onChange={(tries) => patch({ tries })} />
            <NumberField label="Timeout (ms)" value={data.timeoutMs} min={1000} max={30000} onChange={(timeoutMs) => patch({ timeoutMs })} />
          </div>

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-muted-foreground">DTMF Options</span>
              <span className="font-mono text-[11px] text-muted-foreground">keys: {data.validDigits || "—"}</span>
            </div>

            {data.options.map((opt) => (
              <div key={opt.id} className="flex items-center gap-1.5">
                <Select
                  value={opt.digit}
                  onValueChange={(digit) => digit && updateMenuOption(node.id, opt.id, { digit: digit as DtmfDigit })}
                >
                  <SelectTrigger className="h-8 w-14 font-mono">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {DTMF_DIGITS.map((d) => (
                      <SelectItem key={d} value={d} className="font-mono">{d}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                <Input
                  value={opt.label}
                  placeholder="Branch label"
                  onChange={(e) => updateMenuOption(node.id, opt.id, { label: e.target.value })}
                  className="h-8 flex-1 text-sm"
                />
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="text-muted-foreground hover:text-destructive"
                  onClick={() => removeMenuOption(node.id, opt.id)}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </Button>
              </div>
            ))}

            <Button variant="outline" size="sm" className="w-full" onClick={() => addMenuOption(node.id, nextDigit)}>
              <Plus className="h-3.5 w-3.5" /> Add key option
            </Button>
          </div>
        </>
      );
    }

    case "play":
      return (
        <>
          <PromptEditor label="Message" value={data.prompt} onChange={(prompt) => patch({ prompt })} />
          <ToggleRow label="Allow barge-in" hint="A key press stops the message and is saved as the last digit" checked={data.bargeIn} onChange={(bargeIn) => patch({ bargeIn })} />
        </>
      );

    case "condition":
      return (
        <>
          <SelectField
            label="Variable"
            value={data.variable}
            options={CONDITION_VARIABLES.map((v) => ({ value: v, label: VARIABLE_LABELS[v] }))}
            onChange={(variable) => patch({ variable: variable as ConditionVariable })}
          />
          {data.variable === "custom" && (
            <FormField label="Variable name" hint="Set by Collect input, Webhook or Set variable">
              <Input
                value={data.customVariable ?? ""}
                placeholder="e.g. account"
                onChange={(e) => patch({ customVariable: e.target.value })}
                className="font-mono text-sm"
              />
            </FormField>
          )}
          <SelectField
            label="Operator"
            value={data.operator}
            options={CONDITION_OPERATORS.map((op) => ({ value: op, label: OPERATOR_LABELS[op] }))}
            onChange={(operator) => patch({ operator: operator as ConditionOperator })}
          />
          <FormField
            label="Match value"
            hint={data.operator === "in_range" ? "Format: min,max (e.g. 09:00,17:00)" : undefined}
          >
            <Input
              value={data.value}
              placeholder={data.operator === "regex" ? "^1800" : "Value to compare"}
              onChange={(e) => patch({ value: e.target.value })}
              className="font-mono text-sm"
            />
          </FormField>
          <ToggleRow label="Ignore case" checked={data.ignoreCase} onChange={(ignoreCase) => patch({ ignoreCase })} />
        </>
      );

    case "transfer":
      return (
        <>
          <FormField label="Department" hint="Routes to the call queue with this id">
            <Input value={data.department ?? ""} placeholder="e.g. sales" onChange={(e) => patch({ department: e.target.value })} />
          </FormField>
          <FormField label="Or extension">
            <Input value={data.extension ?? ""} placeholder="e.g. 1001" className="font-mono" onChange={(e) => patch({ extension: e.target.value })} />
          </FormField>
          <FormField label="Or phone number" hint="Called through the trunk and billed to the flow's owner">
            <Input value={data.number ?? ""} placeholder="e.g. +14155550100" className="font-mono" onChange={(e) => patch({ number: e.target.value })} />
          </FormField>
          <FormField label="Or mailbox" hint="Send the caller straight to this extension's voicemail">
            <Input value={data.mailbox ?? ""} placeholder="e.g. 1001" className="font-mono" onChange={(e) => patch({ mailbox: e.target.value })} />
          </FormField>
          <NumberField label="Ring timeout (s)" value={data.ringSeconds} min={5} max={120} onChange={(ringSeconds) => patch({ ringSeconds })} />
          <ToggleRow label="Attended transfer" hint="Tell the person who answers who is calling; they press 1 to accept" checked={data.attended} onChange={(attended) => patch({ attended })} />
        </>
      );

    case "queue":
      return <QueueFields data={data} patch={patch} />;

    case "voicemail":
      return (
        <>
          <FormField label="Mailbox extension" hint="Blank defaults to caller extension">
            <Input value={data.mailbox ?? ""} placeholder="e.g. 1001" className="font-mono" onChange={(e) => patch({ mailbox: e.target.value })} />
          </FormField>
          <NumberField label="Max length (s)" value={data.maxSeconds} min={10} max={600} onChange={(maxSeconds) => patch({ maxSeconds })} />
          <PromptEditor label="Greeting" value={data.greeting} onChange={(greeting) => patch({ greeting })} />
        </>
      );

    case "email":
      return <EmailFields data={data} patch={patch} />;

    case "webhook":
      return <WebhookFields data={data} patch={patch} />;

    case "collect":
      return <CollectFields data={data} patch={patch} />;

    case "set_variable":
      return <SetVariableFields data={data} patch={patch} />;

    case "goto_flow":
      return <GotoFlowFields data={data} patch={patch} />;

    case "business_hours":
      return (
        <InfoBanner tone="info">
          Uses the company schedule from the <b>Working Hours</b> tab, including holidays. Wire <b>open</b>,{" "}
          <b>closed</b> and optionally <b>holiday</b> (falls back to closed). The result is saved as{" "}
          <code>${"{business_hours}"}</code>.
        </InfoBanner>
      );

    case "ai_agent":
      return <AiAgentSelectFields nodeId={node.id} agentId={data.agentId} updateNodeData={updateNodeData} />;

    case "meeting_join":
      return <MeetingJoinFields data={data} patch={patch} />;

    case "conference_join":
      return (
        <>
          <InfoBanner tone="info">
            Phone callers join a conference with the <b>Room</b> number and <b>PIN</b> shown to members in the
            call screen. Wire <b>if not admitted</b> for wrong entries, locked or full rooms.
          </InfoBanner>
          <PromptEditor label="Room number prompt" value={data.roomPrompt} onChange={(roomPrompt) => patch({ roomPrompt })} />
          <PromptEditor label="PIN prompt" value={data.pinPrompt} onChange={(pinPrompt) => patch({ pinPrompt })} />
          <NumberField label="Tries" value={data.tries} min={1} max={5} onChange={(tries) => patch({ tries })} />
        </>
      );

    case "hangup":
      return <InfoBanner tone="neutral">Terminal block — disconnects the active call leg cleanly.</InfoBanner>;
  }
}

function useConnectors(type: GoConnector["type"]) {
  const [connectors, setConnectors] = useState<GoConnector[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    goApi.connectors
      .list()
      .then((all) => setConnectors(all.filter((c) => c.type === type)))
      .catch(() => {})
      .finally(() => setLoading(false));
  }, [type]);

  return { connectors, loading };
}

function ConnectorPicker({
  type,
  label,
  value,
  onChange,
}: {
  type: GoConnector["type"];
  label: string;
  value: string;
  onChange: (connectorId: string) => void;
}) {
  const { connectors, loading } = useConnectors(type);
  return (
    <SelectField
      label={label}
      value={value}
      disabled={loading || connectors.length === 0}
      placeholder={loading ? "Loading…" : connectors.length === 0 ? `No ${type} connectors` : "Pick connector"}
      options={connectors.map((c) => ({ value: String(c.id), label: `${c.name}${c.enabled ? "" : " (disabled)"}` }))}
      onChange={onChange}
    />
  );
}

function EmailFields({ data, patch }: { data: EmailNodeData; patch: (next: Record<string, unknown>) => void }) {
  return (
    <>
      <InfoBanner tone="warning">Experimental — triggers an email when reached, then continues.</InfoBanner>
      <ConnectorPicker type="email" label="Email connector" value={data.connectorId} onChange={(connectorId) => patch({ connectorId })} />
      <FormField label="To">
        <Input value={data.to} placeholder="ops@example.com, ${caller_id}" onChange={(e) => patch({ to: e.target.value })} />
      </FormField>
      <FormField label="Subject">
        <Input value={data.subject} onChange={(e) => patch({ subject: e.target.value })} />
      </FormField>
      <FormField label="Body">
        <Textarea rows={3} value={data.body} onChange={(e) => patch({ body: e.target.value })} />
      </FormField>
    </>
  );
}

function WebhookFields({ data, patch }: { data: WebhookNodeData; patch: (next: Record<string, unknown>) => void }) {
  const updateAssign = (next: VariableAssignment[]) => patch({ assign: next });

  return (
    <>
      <InfoBanner tone="info">
        Calls the connector&apos;s URL. Continues on <b>success</b> (2xx) or <b>failure</b>; the status is saved as{" "}
        <code>${"{http_status}"}</code>.
      </InfoBanner>
      <ConnectorPicker type="webhook" label="Webhook connector" value={data.connectorId} onChange={(connectorId) => patch({ connectorId })} />
      <FormField label="Body (JSON)" hint="Blank sends call details. Use ${caller_id}, ${digits} or saved variables.">
        <Textarea
          rows={4}
          value={data.body}
          placeholder={'{"phone": "${caller_id}", "account": "${digits}"}'}
          onChange={(e) => patch({ body: e.target.value })}
          className="font-mono text-xs"
        />
      </FormField>
      <NumberField label="Timeout (ms)" value={data.timeoutMs} min={500} max={15000} onChange={(timeoutMs) => patch({ timeoutMs })} />

      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <span className="text-xs font-medium text-muted-foreground">Save response fields</span>
          <Button type="button" size="xs" variant="ghost" onClick={() => updateAssign([...data.assign, { variable: "", path: "" }])}>
            <Plus className="h-3 w-3" /> Add
          </Button>
        </div>
        {data.assign.map((a, i) => (
          <div key={i} className="flex items-center gap-1.5">
            <Input
              value={a.variable}
              placeholder="variable"
              onChange={(e) => updateAssign(data.assign.map((x, idx) => (idx === i ? { ...x, variable: e.target.value } : x)))}
              className="h-8 w-28 font-mono text-xs"
            />
            <Input
              value={a.path}
              placeholder="customer.name"
              onChange={(e) => updateAssign(data.assign.map((x, idx) => (idx === i ? { ...x, path: e.target.value } : x)))}
              className="h-8 flex-1 font-mono text-xs"
            />
            <Button type="button" size="icon-sm" variant="ghost" onClick={() => updateAssign(data.assign.filter((_, idx) => idx !== i))}>
              <Trash2 className="h-3.5 w-3.5" />
            </Button>
          </div>
        ))}
      </div>
    </>
  );
}

function CollectFields({ data, patch }: { data: CollectNodeData; patch: (next: Record<string, unknown>) => void }) {
  return (
    <>
      <PromptEditor label="Prompt" value={data.prompt} onChange={(prompt) => patch({ prompt })} />
      <FormField label="Save to variable" hint={`Use it later as \${${data.variable || "name"}}`}>
        <Input
          value={data.variable}
          placeholder="account"
          onChange={(e) => patch({ variable: e.target.value.replace(/[^A-Za-z0-9_]/g, "") })}
          className="font-mono text-sm"
        />
      </FormField>
      <div className="grid grid-cols-2 gap-3">
        <NumberField label="Min digits" value={data.minDigits} min={1} max={32} onChange={(minDigits) => patch({ minDigits })} />
        <NumberField label="Max digits" value={data.maxDigits} min={1} max={32} onChange={(maxDigits) => patch({ maxDigits })} />
        <NumberField label="First key wait (ms)" value={data.timeoutMs} min={1000} max={30000} onChange={(timeoutMs) => patch({ timeoutMs })} />
        <NumberField label="Between keys (ms)" value={data.interDigitMs} min={500} max={10000} onChange={(interDigitMs) => patch({ interDigitMs })} />
        <NumberField label="Tries" value={data.tries} min={1} max={5} onChange={(tries) => patch({ tries })} />
        <SelectField
          label="Finish key"
          value={data.terminator || "none"}
          options={[
            { value: "#", label: "#" },
            { value: "*", label: "*" },
            { value: "none", label: "None" },
          ]}
          onChange={(t) => patch({ terminator: t === "none" ? "" : t })}
        />
      </div>
      <FormField label="Must match (regex)" hint="Optional, e.g. ^\d{10}$">
        <Input value={data.pattern} placeholder="^\d{10}$" onChange={(e) => patch({ pattern: e.target.value })} className="font-mono text-sm" />
      </FormField>
      <PromptEditor
        label="Invalid entry prompt"
        value={data.invalidPrompt ?? emptyPrompt()}
        onChange={(invalidPrompt) => patch({ invalidPrompt })}
      />
    </>
  );
}

function SetVariableFields({ data, patch }: { data: SetVariableNodeData; patch: (next: Record<string, unknown>) => void }) {
  const update = (next: SetVariableNodeData["assignments"]) => patch({ assignments: next });

  return (
    <>
      <InfoBanner tone="info">
        Values can use <code>${"{caller_id}"}</code>, <code>${"{digits}"}</code> or earlier variables. Use them in prompts,
        conditions (Flow variable) and webhooks.
      </InfoBanner>
      <div className="space-y-2">
        {data.assignments.map((a, i) => (
          <div key={i} className="flex items-center gap-1.5">
            <Input
              value={a.variable}
              placeholder="name"
              onChange={(e) =>
                update(data.assignments.map((x, idx) => (idx === i ? { ...x, variable: e.target.value.replace(/[^A-Za-z0-9_]/g, "") } : x)))
              }
              className="h-8 w-28 font-mono text-xs"
            />
            <Input
              value={a.value}
              placeholder="value or ${var}"
              onChange={(e) => update(data.assignments.map((x, idx) => (idx === i ? { ...x, value: e.target.value } : x)))}
              className="h-8 flex-1 font-mono text-xs"
            />
            <Button type="button" size="icon-sm" variant="ghost" onClick={() => update(data.assignments.filter((_, idx) => idx !== i))}>
              <Trash2 className="h-3.5 w-3.5" />
            </Button>
          </div>
        ))}
        <Button variant="outline" size="sm" className="w-full" onClick={() => update([...data.assignments, { variable: "", value: "" }])}>
          <Plus className="h-3.5 w-3.5" /> Add variable
        </Button>
      </div>
    </>
  );
}

function GotoFlowFields({ data, patch }: { data: GotoFlowNodeData; patch: (next: Record<string, unknown>) => void }) {
  const currentExt = useBuilderStore((s) => s.extension);
  const [flows, setFlows] = useState<IvrFlowSummary[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    ivrApi.listFlows().then(setFlows).catch(() => {}).finally(() => setLoading(false));
  }, []);

  const targets = flows.filter((f) => f.extension && f.extension !== currentExt);

  return (
    <>
      <InfoBanner tone="info">
        Hands the call to another flow&apos;s start, keeping collected variables. Takes <b>if unavailable</b> when the
        flow is missing or disabled.
      </InfoBanner>
      <SelectField
        label="Target flow"
        value={data.extension}
        disabled={loading || targets.length === 0}
        placeholder={loading ? "Loading…" : targets.length === 0 ? "No other flows" : "Pick flow"}
        options={targets.map((f) => ({ value: f.extension, label: `${f.name} (${f.extension})${f.enabled ? "" : " — disabled"}` }))}
        onChange={(extension) => patch({ extension })}
      />
    </>
  );
}

function QueueFields({ data, patch }: { data: QueueNodeData; patch: (next: Record<string, unknown>) => void }) {
  const [queues, setQueues] = useState<GoQueue[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    goApi.queues.list().then(setQueues).catch(() => {}).finally(() => setLoading(false));
  }, []);

  const known = queues.some((q) => q.slug === data.queue);
  const clamp = (n: number, min: number, max: number) => (Number.isFinite(n) ? Math.min(max, Math.max(min, Math.round(n))) : min);

  return (
    <>
      <InfoBanner tone="info">
        Holds the caller in the queue. The flow ends once an agent answers or the caller asks for a callback. Wire{" "}
        <b>if nobody answers in time</b> and <b>if closed / no agents</b>; unwired, the queue&apos;s own overflow applies.
      </InfoBanner>
      {queues.length > 0 && (
        <SelectField
          label="Queue"
          value={known ? data.queue : ""}
          placeholder="Select queue"
          options={queues.map((q) => ({ value: q.slug, label: `${q.name} (${q.slug})${q.enabled ? "" : " — disabled"}` }))}
          onChange={(queue) => patch({ queue })}
        />
      )}
      {(queues.length === 0 || !known) && (
        <FormField
          label={queues.length > 0 ? "Or queue id" : "Queue id"}
          hint={loading ? "Loading queues…" : queues.length === 0 ? "No queues loaded — type the queue id" : undefined}
        >
          <Input
            value={data.queue}
            placeholder="support"
            className="font-mono text-sm"
            onChange={(e) => patch({ queue: e.target.value.toLowerCase().replace(/[^a-z0-9]/g, "") })}
          />
        </FormField>
      )}
      <div className="grid grid-cols-2 gap-3">
        <NumberField
          label="Priority (0-9)"
          value={data.priority ?? 0}
          min={0}
          max={9}
          hint="Higher is served first"
          onChange={(n) => patch({ priority: clamp(n, 0, 9) })}
        />
        <NumberField
          label="Max wait (s)"
          value={data.maxWaitSecs ?? 0}
          min={0}
          max={7200}
          hint="0 = queue default"
          onChange={(n) => patch({ maxWaitSecs: clamp(n, 0, 7200) })}
        />
      </div>
      <FormField label="Required skills" hint="Comma-separated; an agent needs all of them">
        <Input
          value={data.skills ?? ""}
          placeholder="e.g. billing, spanish"
          className="font-mono text-sm"
          onChange={(e) => patch({ skills: e.target.value })}
        />
      </FormField>
    </>
  );
}

function AiAgentSelectFields({
  nodeId,
  agentId,
  updateNodeData,
}: {
  nodeId: string;
  agentId: string;
  updateNodeData: (id: string, patch: Record<string, unknown>) => void;
}) {
  const [agents, setAgents] = useState<GoAiAgent[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    goApi.aiAgents.list().then(setAgents).catch(() => {}).finally(() => setLoading(false));
  }, []);

  return (
    <>
      <InfoBanner tone="info">
        Hands the call to your AI voice agent until the caller hangs up. Replies use the IVR voice (Kokoro/Piper).
        Takes <b>if unavailable</b> when media streaming is off or the agent can&apos;t start.
      </InfoBanner>
      <SelectField
        label="AI agent"
        value={agentId}
        disabled={loading || agents.length === 0}
        placeholder={loading ? "Loading…" : agents.length === 0 ? "No AI agents yet" : "Select agent"}
        options={agents.map((a) => ({ value: String(a.id), label: `${a.name}${a.enabled ? "" : " (disabled)"}` }))}
        onChange={(id) => updateNodeData(nodeId, { agentId: id })}
      />
    </>
  );
}

function MeetingJoinFields({
  data,
  patch,
}: {
  data: MeetingJoinNodeData;
  patch: (next: Record<string, unknown>) => void;
}) {
  const providers = data.providers ?? [];
  const updateProviders = (next: { digit: string; domain: string }[]) => patch({ providers: next });

  return (
    <>
      <InfoBanner tone="info">Experimental — collects meeting ID/provider and bridges the caller.</InfoBanner>
      <SelectField
        label="Join mode"
        value={data.joinType}
        options={[
          { value: "external", label: "External (provider menu)" },
          { value: "internal", label: "Internal (lookup API)" },
        ]}
        onChange={(joinType) => patch({ joinType })}
      />
      {data.joinType === "internal" ? (
        <>
          <PromptEditor label="Prompt" value={data.prompt ?? emptyPrompt("Enter your meeting ID.")} onChange={(prompt) => patch({ prompt })} />
          <FormField label="Lookup API URL">
            <Input value={data.apiUrl ?? ""} placeholder="https://api.example.com/meetings/${digits}" onChange={(e) => patch({ apiUrl: e.target.value })} />
          </FormField>
          <SelectField
            label="Method"
            value={data.method ?? "GET"}
            options={[{ value: "GET", label: "GET" }, { value: "POST", label: "POST" }]}
            onChange={(method) => patch({ method })}
          />
        </>
      ) : (
        <>
          <PromptEditor label="Provider prompt" value={data.providerPrompt ?? emptyPrompt()} onChange={(providerPrompt) => patch({ providerPrompt })} />
          <PromptEditor label="Meeting ID prompt" value={data.idPrompt ?? emptyPrompt()} onChange={(idPrompt) => patch({ idPrompt })} />
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-muted-foreground">Providers</span>
              <Button type="button" size="xs" variant="ghost" onClick={() => updateProviders([...providers, { digit: "", domain: "" }])}>
                <Plus className="h-3 w-3" /> Add
              </Button>
            </div>
            {providers.map((p, i) => (
              <div key={i} className="flex items-center gap-1.5">
                <Input
                  value={p.digit}
                  placeholder="1"
                  onChange={(e) => updateProviders(providers.map((x, idx) => (idx === i ? { ...x, digit: e.target.value } : x)))}
                  className="w-12 font-mono text-sm"
                />
                <Input
                  value={p.domain}
                  placeholder="zoomcrc.com"
                  onChange={(e) => updateProviders(providers.map((x, idx) => (idx === i ? { ...x, domain: e.target.value } : x)))}
                  className="flex-1 text-sm"
                />
                <Button type="button" size="icon-sm" variant="ghost" onClick={() => updateProviders(providers.filter((_, idx) => idx !== i))}>
                  <Trash2 className="h-3.5 w-3.5" />
                </Button>
              </div>
            ))}
          </div>
        </>
      )}
    </>
  );
}
