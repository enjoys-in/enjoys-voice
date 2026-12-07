"use client";

import { useMemo, useRef, useState } from "react";
import {
  ArrowLeft,
  Save,
  Loader2,
  Download,
  Upload,
  Undo2,
  Redo2,
  LayoutGrid,
  Play,
  AlertTriangle,
  CheckCircle2,
  AudioLines,
} from "lucide-react";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { StatusBadge } from "@/app/components/ui/saas-kit";
import { useBuilderStore } from "../store/builder.store";
import { validateIvrFlow } from "../ivr.templates";
import { VoiceChoice } from "./VoiceChoice";

function safeFileStem(name: string, extension: string): string {
  const base = (name || extension || "ivr-flow").trim();
  const slug = base.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");
  return `ivr-${slug || "flow"}`;
}

export function Toolbar({
  onBack,
  simOpen,
  onToggleSim,
}: {
  onBack: () => void;
  simOpen: boolean;
  onToggleSim: () => void;
}) {
  const name = useBuilderStore((s) => s.name);
  const extension = useBuilderStore((s) => s.extension);
  const enabled = useBuilderStore((s) => s.enabled);
  const ttsProvider = useBuilderStore((s) => s.ttsProvider);
  const ttsVoice = useBuilderStore((s) => s.ttsVoice);
  const dirty = useBuilderStore((s) => s.dirty);
  const saving = useBuilderStore((s) => s.saving);
  const readOnly = useBuilderStore((s) => s.readOnly);
  const nodes = useBuilderStore((s) => s.nodes);
  const edges = useBuilderStore((s) => s.edges);
  const canUndo = useBuilderStore((s) => s.past.length > 0);
  const canRedo = useBuilderStore((s) => s.future.length > 0);

  const setMeta = useBuilderStore((s) => s.setMeta);
  const save = useBuilderStore((s) => s.save);
  const undo = useBuilderStore((s) => s.undo);
  const redo = useBuilderStore((s) => s.redo);
  const autoLayout = useBuilderStore((s) => s.autoLayout);
  const selectNode = useBuilderStore((s) => s.selectNode);
  const exportFlow = useBuilderStore((s) => s.exportFlow);
  const importFlow = useBuilderStore((s) => s.importFlow);

  const fileInputRef = useRef<HTMLInputElement>(null);
  const [importError, setImportError] = useState<string | null>(null);
  const [showIssues, setShowIssues] = useState(false);
  const [showVoice, setShowVoice] = useState(false);

  const issues = useMemo(() => validateIvrFlow(nodes, edges), [nodes, edges]);

  const handleExport = () => {
    const data = exportFlow();
    const blob = new Blob([JSON.stringify(data, null, 2)], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${safeFileStem(name, extension)}.json`;
    a.click();
    URL.revokeObjectURL(url);
  };

  const handleImportFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    setImportError(null);
    try {
      const parsed = JSON.parse(await file.text());
      const result = importFlow(parsed);
      if (!result.ok) setImportError(result.error);
    } catch {
      setImportError("Expected valid IVR JSON.");
    }
  };

  return (
    <div className="relative flex flex-wrap items-center gap-2.5 border-b border-border/60 bg-card/60 px-3 py-2 backdrop-blur-md">
      <Button variant="ghost" size="icon-sm" onClick={onBack} title="Back to IVR flows">
        <ArrowLeft className="h-4 w-4" />
      </Button>

      <Input
        value={name}
        placeholder="Flow name"
        onChange={(e) => setMeta({ name: e.target.value })}
        disabled={readOnly}
        className="h-8 w-44 text-sm font-medium sm:w-52"
      />

      <div className="flex items-center gap-1.5 rounded-lg border border-border/60 bg-background/60 px-2 py-0.5">
        <span className="text-[11px] font-medium text-muted-foreground">DID</span>
        <Input
          value={extension}
          placeholder="6000"
          onChange={(e) => setMeta({ extension: e.target.value })}
          disabled={readOnly}
          className="h-6 w-16 border-0 bg-transparent px-1 font-mono text-xs shadow-none focus-visible:ring-0"
        />
      </div>

      <div className="flex items-center gap-1.5 px-1">
        <Switch checked={enabled} disabled={readOnly} onCheckedChange={(v) => setMeta({ enabled: v })} />
        <Label className="text-xs text-muted-foreground">{enabled ? "Live" : "Paused"}</Label>
      </div>

      <div className="relative">
        <Button
          variant="outline"
          size="sm"
          onClick={() => setShowVoice((v) => !v)}
          title="Voice for this flow's text prompts"
        >
          <AudioLines className="h-3.5 w-3.5" />
          {ttsProvider ? `Voice: ${ttsProvider}` : "Voice: default"}
        </Button>

        {showVoice && (
          <div className="absolute top-9 left-0 z-50 w-80 space-y-2 rounded-xl border border-border bg-popover p-3 shadow-xl">
            <div className="flex items-center justify-between text-[11px] font-semibold text-muted-foreground">
              <span>Flow voice</span>
              <button type="button" onClick={() => setShowVoice(false)} className="hover:text-foreground">
                Close
              </button>
            </div>
            <p className="text-[11px] text-muted-foreground">
              Every text prompt in this flow is spoken with this voice, unless a prompt picks its own.
            </p>
            <VoiceChoice
              provider={ttsProvider}
              voice={ttsVoice}
              inheritLabel="Workspace default"
              sampleText={`Thanks for calling ${name || "us"}.`}
              disabled={readOnly}
              onChange={(provider, voice) => setMeta({ ttsProvider: provider, ttsVoice: voice })}
            />
          </div>
        )}
      </div>

      {/* Validation badge */}
      <div className="relative">
        <button
          type="button"
          onClick={() => issues.length > 0 && setShowIssues((v) => !v)}
          className="inline-flex items-center"
        >
          {issues.length === 0 ? (
            <StatusBadge label="Ready" tone="success" />
          ) : (
            <span className="inline-flex items-center gap-1 rounded-full border border-warning/30 bg-warning/10 px-2 py-0.5 text-[11px] font-medium text-warning">
              <AlertTriangle className="h-3 w-3" />
              {issues.length} {issues.length === 1 ? "check" : "checks"}
            </span>
          )}
        </button>

        {showIssues && issues.length > 0 && (
          <div className="absolute top-8 left-0 z-50 w-72 rounded-xl border border-border bg-popover p-2 shadow-xl">
            <div className="mb-1 flex items-center justify-between px-1.5 text-[11px] font-semibold text-muted-foreground">
              <span>Flow checks</span>
              <button type="button" onClick={() => setShowIssues(false)} className="hover:text-foreground">
                Close
              </button>
            </div>
            <div className="max-h-56 space-y-1 overflow-y-auto">
              {issues.map((issue, idx) => (
                <button
                  key={`${issue.nodeId}_${idx}`}
                  type="button"
                  onClick={() => {
                    selectNode(issue.nodeId);
                    setShowIssues(false);
                  }}
                  className="flex w-full items-start gap-2 rounded-lg px-2 py-1.5 text-left text-xs hover:bg-accent"
                >
                  <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-warning" />
                  <span>{issue.message}</span>
                </button>
              ))}
            </div>
          </div>
        )}
      </div>

      <div className="ml-auto flex flex-wrap items-center gap-1.5">
        {importError && <span className="text-xs text-destructive">{importError}</span>}

        {!readOnly && (
          <>
            <Button variant="ghost" size="icon-sm" onClick={undo} disabled={!canUndo} title="Undo (Ctrl+Z)">
              <Undo2 className="h-4 w-4" />
            </Button>
            <Button variant="ghost" size="icon-sm" onClick={redo} disabled={!canRedo} title="Redo (Ctrl+Y)">
              <Redo2 className="h-4 w-4" />
            </Button>
            <Button variant="ghost" size="icon-sm" onClick={autoLayout} title="Auto-arrange blocks">
              <LayoutGrid className="h-4 w-4" />
            </Button>
          </>
        )}

        <Button variant={simOpen ? "secondary" : "outline"} size="sm" onClick={onToggleSim}>
          <Play className="h-3.5 w-3.5 text-success" />
          Simulate
        </Button>

        <input
          ref={fileInputRef}
          type="file"
          accept="application/json,.json"
          className="hidden"
          onChange={handleImportFile}
        />

        {!readOnly && (
          <Button variant="outline" size="sm" onClick={() => fileInputRef.current?.click()}>
            <Upload className="h-3.5 w-3.5" />
            Import
          </Button>
        )}

        <Button variant="outline" size="sm" onClick={handleExport}>
          <Download className="h-3.5 w-3.5" />
          Export
        </Button>

        {readOnly ? (
          <StatusBadge label="Read-only" tone="neutral" />
        ) : (
          <Button size="sm" onClick={() => void save()} disabled={saving || !dirty}>
            {saving ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : dirty ? (
              <Save className="h-3.5 w-3.5" />
            ) : (
              <CheckCircle2 className="h-3.5 w-3.5" />
            )}
            {saving ? "Saving…" : dirty ? "Save flow" : "Saved"}
          </Button>
        )}
      </div>
    </div>
  );
}
