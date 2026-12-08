"use client";

import { useEffect, useState } from "react";
import { Plus, Pencil, Trash2, Save, Loader2, Bot, Mic, Brain, Volume2, AudioLines } from "lucide-react";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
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
  SegmentedTabs,
  StatusBadge,
  ToggleRow,
} from "../../components/ui/saas-kit";
import { EmptyState } from "../../components/ui/EmptyState";
import {
  goApi,
  GO_AI_AGENT_STT_PROVIDERS,
  GO_AI_AGENT_LLM_PROVIDERS,
  GO_AI_AGENT_TTS_PROVIDERS,
  GO_AI_AGENT_REALTIME_PROVIDERS,
  GO_AI_AGENT_REALTIME_VOICES,
  type GoAiAgent,
  type GoAiAgentInput,
  type GoAiAgentMode,
} from "../../lib/go-api";
import { VoicePicker } from "./VoicePicker";

const MODE_OPTIONS: { value: GoAiAgentMode; label: string }[] = [
  { value: "pipeline", label: "Pipeline" },
  { value: "realtime", label: "Realtime" },
];

const MODE_HINTS: Record<GoAiAgentMode, string> = {
  pipeline: "Speech-to-text → LLM → text-to-speech, each provider swappable.",
  realtime:
    "One speech-to-speech model, lowest latency. Works on Twilio/Plivo calls today; FreeSWITCH/IVR calls need two-way audio.",
};

export function AiAgentsTab() {
  const [agents, setAgents] = useState<GoAiAgent[] | null>(null);
  const [loadErr, setLoadErr] = useState(false);
  const [draft, setDraft] = useState<GoAiAgent | null>(null);
  const [creating, setCreating] = useState(false);
  const [toDelete, setToDelete] = useState<GoAiAgent | null>(null);

  const load = async () => {
    try {
      setAgents(await goApi.aiAgents.list());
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
      ownerExtension: "",
      mode: "pipeline",
      name: "",
      greeting: "",
      language: "en",
      sttProvider: GO_AI_AGENT_STT_PROVIDERS[0],
      llmProvider: GO_AI_AGENT_LLM_PROVIDERS[0],
      llmModel: "gpt-4o-mini",
      systemPrompt: "",
      temperature: 0.7,
      ttsProvider: GO_AI_AGENT_TTS_PROVIDERS[1],
      ttsVoice: "",
      realtimeProvider: GO_AI_AGENT_REALTIME_PROVIDERS[0],
      realtimeModel: "",
      realtimeVoice: "",
      enabled: true,
      createdAt: "",
      updatedAt: "",
    });
  };

  const toggleEnabled = async (agent: GoAiAgent) => {
    await goApi.aiAgents.update(agent.id, { enabled: !agent.enabled });
    await load();
  };

  const handleDelete = async () => {
    if (!toDelete) return;
    const id = toDelete.id;
    setToDelete(null);
    await goApi.aiAgents.remove(id);
    await load();
  };

  if (loadErr) {
    return (
      <div className="space-y-4">
        <PageHeader icon={Bot} title="AI Voice Agents" />
        <InfoBanner tone="danger">Couldn&apos;t load your AI agents. Please try again.</InfoBanner>
      </div>
    );
  }

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Bot}
        title="AI Voice Agents"
        description="Configure conversational AI personas for IVR branches, inbound routing, and fallback handling."
        actions={
          <Button onClick={openCreate}>
            <Plus className="h-4 w-4" /> New AI agent
          </Button>
        }
      />

      {agents === null ? (
        <div className="space-y-2">
          <Skeleton className="h-24 w-full rounded-xl" />
          <Skeleton className="h-24 w-full rounded-xl" />
        </div>
      ) : agents.length === 0 ? (
        <EmptyState
          icon={<Bot className="h-5 w-5" />}
          title="No AI agents yet"
          description="Create an AI voice agent and connect it to any IVR Menu branch."
          action={
            <Button onClick={openCreate}>
              <Plus className="h-4 w-4" /> Create first agent
            </Button>
          }
        />
      ) : (
        <div className="grid gap-3 md:grid-cols-2">
          {agents.map((a) => (
            <Card key={a.id} className="border-border/60 bg-card/70">
              <CardContent className="flex items-start justify-between gap-3 p-4">
                <div className="min-w-0 space-y-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <Bot className="h-4 w-4 shrink-0 text-cyan-500" />
                    <span className="truncate font-semibold">{a.name}</span>
                    <Badge variant="outline" className="text-[10px] uppercase">{a.language}</Badge>
                    <Badge variant="outline" className="text-[10px]">{a.mode === "realtime" ? "Realtime" : "Pipeline"}</Badge>
                    <StatusBadge
                      label={a.enabled ? "Active" : "Paused"}
                      tone={a.enabled ? "success" : "neutral"}
                      dot={a.enabled}
                    />
                  </div>
                  {a.greeting && (
                    <p className="line-clamp-1 text-xs italic text-muted-foreground">“{a.greeting}”</p>
                  )}
                  <ProviderBadges agent={a} />
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <Switch checked={a.enabled} onCheckedChange={() => void toggleEnabled(a)} aria-label="Toggle agent" />
                  <Button variant="ghost" size="icon-sm" onClick={() => { setCreating(false); setDraft(a); }} aria-label="Edit agent">
                    <Pencil className="h-4 w-4" />
                  </Button>
                  <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-destructive" onClick={() => setToDelete(a)} aria-label="Delete agent">
                    <Trash2 className="h-4 w-4" />
                  </Button>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      <AgentDialog
        draft={draft}
        creating={creating}
        onClose={() => setDraft(null)}
        onSaved={async () => {
          setDraft(null);
          await load();
        }}
      />

      <ConfirmDialog
        open={!!toDelete}
        title="Delete this AI agent?"
        description="IVR blocks using this agent will need a new selection."
        confirmLabel="Delete agent"
        onCancel={() => setToDelete(null)}
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}

function ProviderBadges({ agent: a }: { agent: GoAiAgent }) {
  if (a.mode === "realtime") {
    return (
      <div className="flex flex-wrap gap-1.5">
        <Badge variant="secondary" className="gap-1 text-[10px]">
          <AudioLines className="h-2.5 w-2.5" /> {a.realtimeProvider}
          {a.realtimeModel ? ` · ${a.realtimeModel}` : ""}
          {a.realtimeVoice ? ` · ${a.realtimeVoice}` : ""}
        </Badge>
      </div>
    );
  }
  return (
    <div className="flex flex-wrap gap-1.5">
      <Badge variant="secondary" className="gap-1 text-[10px]"><Mic className="h-2.5 w-2.5" /> {a.sttProvider}</Badge>
      <Badge variant="secondary" className="gap-1 text-[10px]">
        <Brain className="h-2.5 w-2.5" /> {a.llmProvider}{a.llmModel ? ` · ${a.llmModel}` : ""}
      </Badge>
      <Badge variant="secondary" className="gap-1 text-[10px]">
        <Volume2 className="h-2.5 w-2.5" /> {a.ttsProvider}{a.ttsVoice ? ` · ${a.ttsVoice}` : ""}
      </Badge>
    </div>
  );
}

function ChipSelect({ options, value, onChange }: { options: readonly string[]; value: string; onChange: (v: string) => void }) {
  return (
    <div className="flex flex-wrap gap-1.5">
      {options.map((o) => (
        <button
          key={o}
          type="button"
          onClick={() => onChange(o)}
          className={
            "rounded-full border px-3 py-1 text-xs capitalize transition-colors " +
            (o === value
              ? "border-primary bg-primary/15 text-primary font-medium"
              : "border-border/60 text-muted-foreground hover:bg-muted/50")
          }
        >
          {o}
        </button>
      ))}
    </div>
  );
}

function AgentDialog({
  draft,
  creating,
  onClose,
  onSaved,
}: {
  draft: GoAiAgent | null;
  creating: boolean;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [mode, setMode] = useState<GoAiAgentMode>("pipeline");
  const [name, setName] = useState("");
  const [greeting, setGreeting] = useState("");
  const [language, setLanguage] = useState("en");
  const [sttProvider, setSttProvider] = useState<string>(GO_AI_AGENT_STT_PROVIDERS[0]);
  const [llmProvider, setLlmProvider] = useState<string>(GO_AI_AGENT_LLM_PROVIDERS[0]);
  const [llmModel, setLlmModel] = useState("");
  const [systemPrompt, setSystemPrompt] = useState("");
  const [temperature, setTemperature] = useState("0.7");
  const [ttsProvider, setTtsProvider] = useState<string>(GO_AI_AGENT_TTS_PROVIDERS[1]);
  const [ttsVoice, setTtsVoice] = useState("");
  const [realtimeProvider, setRealtimeProvider] = useState<string>(GO_AI_AGENT_REALTIME_PROVIDERS[0]);
  const [realtimeModel, setRealtimeModel] = useState("");
  const [realtimeVoice, setRealtimeVoice] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!draft) return;
    setMode(draft.mode || "pipeline");
    setName(draft.name);
    setGreeting(draft.greeting);
    setLanguage(draft.language || "en");
    setSttProvider(draft.sttProvider || GO_AI_AGENT_STT_PROVIDERS[0]);
    setLlmProvider(draft.llmProvider || GO_AI_AGENT_LLM_PROVIDERS[0]);
    setLlmModel(draft.llmModel);
    setSystemPrompt(draft.systemPrompt);
    setTemperature(String(draft.temperature ?? 0.7));
    setTtsProvider(draft.ttsProvider || GO_AI_AGENT_TTS_PROVIDERS[1]);
    setTtsVoice(draft.ttsVoice);
    setRealtimeProvider(draft.realtimeProvider || GO_AI_AGENT_REALTIME_PROVIDERS[0]);
    setRealtimeModel(draft.realtimeModel ?? "");
    setRealtimeVoice(draft.realtimeVoice ?? "");
    setEnabled(draft.enabled);
  }, [draft]);

  const realtime = mode === "realtime";
  const tempNum = Number(temperature);
  const tempValid = Number.isFinite(tempNum) && tempNum >= 0 && tempNum <= 2;
  const valid = name.trim() !== "" && (realtime || tempValid);

  const pickTtsProvider = (provider: string) => {
    if (provider === ttsProvider) return;
    setTtsProvider(provider);
    setTtsVoice("");
  };

  const handleSave = async () => {
    if (!draft || saving || !valid) return;
    setSaving(true);
    const payload: GoAiAgentInput = {
      mode,
      name: name.trim(),
      greeting: greeting.trim(),
      language: language.trim() || "en",
      sttProvider,
      llmProvider,
      llmModel: llmModel.trim(),
      systemPrompt: systemPrompt.trim(),
      temperature: tempValid ? tempNum : undefined,
      ttsProvider,
      ttsVoice: ttsVoice.trim(),
      realtimeProvider,
      realtimeModel: realtimeModel.trim(),
      realtimeVoice: realtimeVoice.trim(),
      enabled,
    };
    try {
      if (creating) await goApi.aiAgents.create(payload);
      else await goApi.aiAgents.update(draft.id, payload);
      onSaved();
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={!!draft} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{creating ? "New AI voice agent" : "Edit AI voice agent"}</DialogTitle>
          <DialogDescription>Configure the persona and how the agent listens and speaks.</DialogDescription>
        </DialogHeader>
        <div className="grid gap-3.5 py-1">
          <FormField label="Mode" hint={MODE_HINTS[mode]}>
            <SegmentedTabs value={mode} options={MODE_OPTIONS} onChange={setMode} className="w-fit" />
          </FormField>
          <FormField label="Agent name">
            <Input value={name} maxLength={120} placeholder="Front desk concierge" onChange={(e) => setName(e.target.value)} />
          </FormField>
          <FormField label="Greeting">
            <Textarea value={greeting} maxLength={500} rows={2} placeholder="Hi, thanks for calling. How can I help?" onChange={(e) => setGreeting(e.target.value)} />
          </FormField>
          <div className="grid grid-cols-2 gap-3">
            <FormField label="Language">
              <Input value={language} maxLength={16} placeholder="en" onChange={(e) => setLanguage(e.target.value)} />
            </FormField>
            {!realtime && (
              <FormField label="Temperature" error={!tempValid ? "Must be 0–2" : undefined}>
                <Input type="number" min={0} max={2} step={0.1} value={temperature} onChange={(e) => setTemperature(e.target.value)} />
              </FormField>
            )}
          </div>
          <FormField label="System prompt">
            <Textarea value={systemPrompt} maxLength={4000} rows={4} placeholder="You are a concise, friendly phone receptionist." onChange={(e) => setSystemPrompt(e.target.value)} />
          </FormField>
          {realtime ? (
            <>
              <FormField label="Realtime provider">
                <ChipSelect options={GO_AI_AGENT_REALTIME_PROVIDERS} value={realtimeProvider} onChange={setRealtimeProvider} />
              </FormField>
              <FormField label="Model ID" hint="Empty uses the server default.">
                <Input value={realtimeModel} maxLength={120} placeholder="Server default" onChange={(e) => setRealtimeModel(e.target.value)} />
              </FormField>
              <FormField label="Voice" hint="Pick a prebuilt voice or type another; empty uses the provider default.">
                <ChipSelect options={GO_AI_AGENT_REALTIME_VOICES[realtimeProvider] ?? []} value={realtimeVoice} onChange={setRealtimeVoice} />
                <Input value={realtimeVoice} maxLength={120} placeholder="Provider default" onChange={(e) => setRealtimeVoice(e.target.value)} />
              </FormField>
            </>
          ) : (
            <>
              <FormField label="Speech-to-text">
                <ChipSelect options={GO_AI_AGENT_STT_PROVIDERS} value={sttProvider} onChange={setSttProvider} />
              </FormField>
              <FormField label="Language model">
                <ChipSelect options={GO_AI_AGENT_LLM_PROVIDERS} value={llmProvider} onChange={setLlmProvider} />
              </FormField>
              <FormField label="Model ID">
                <Input value={llmModel} maxLength={120} placeholder="gpt-4o-mini" onChange={(e) => setLlmModel(e.target.value)} />
              </FormField>
              <FormField label="Text-to-speech">
                <ChipSelect options={GO_AI_AGENT_TTS_PROVIDERS} value={ttsProvider} onChange={pickTtsProvider} />
              </FormField>
              <VoicePicker
                provider={ttsProvider}
                value={ttsVoice}
                language={language.trim() || "en"}
                sampleText={greeting}
                onChange={setTtsVoice}
              />
            </>
          )}
          <div className="rounded-lg border border-border/50 px-3 py-1.5">
            <ToggleRow label="Agent enabled" checked={enabled} onChange={setEnabled} />
          </div>
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={onClose} disabled={saving}>Cancel</Button>
          <Button onClick={() => void handleSave()} disabled={saving || !valid}>
            {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
            {creating ? "Create agent" : "Save"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
