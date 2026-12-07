"use client";

import type { ReactNode } from "react";
import { Handle, Position } from "@xyflow/react";
import { Volume2 } from "lucide-react";
import { cn } from "@/lib/utils";
import type { NodeMeta } from "../../ivr.constants";
import { useBuilderStore } from "../../store/builder.store";

const HANDLE_COLORS: Record<string, string> = {
  start: "#10b981",
  menu: "#0ea5e9",
  play: "#8b5cf6",
  condition: "#6366f1",
  queue: "#0284c7",
  transfer: "#f59e0b",
  voicemail: "#ec4899",
  email: "#14b8a6",
  ai_agent: "#06b6d4",
  meeting_join: "#d946ef",
  webhook: "#f97316",
  collect: "#84cc16",
  set_variable: "#64748b",
  business_hours: "#eab308",
  goto_flow: "#3b82f6",
  conference_join: "#10b981",
  hangup: "#f43f5e",
};

export function HandlePin({
  type,
  position,
  id,
  color,
  style,
}: {
  type: "source" | "target";
  position: Position;
  id?: string;
  color: string;
  style?: React.CSSProperties;
}) {
  return (
    <Handle
      id={id}
      type={type}
      position={position}
      style={{
        width: 11,
        height: 11,
        background: color,
        border: "2px solid var(--card)",
        ...style,
      }}
    />
  );
}

export function handleColorFor(kind: string): string {
  return HANDLE_COLORS[kind] ?? "#6366f1";
}

/** Shared visual shell for every IVR node, including active simulator highlight. */
export function NodeShell({
  nodeId,
  meta,
  selected,
  title,
  children,
  width = 240,
}: {
  nodeId: string;
  meta: NodeMeta;
  selected: boolean;
  title: string;
  children?: ReactNode;
  width?: number;
}) {
  const isSimActive = useBuilderStore((s) => s.activeSimNodeId === nodeId);
  const Icon = meta.icon;
  const accentText = meta.accent.split(" ")[0];

  return (
    <div
      style={{ width }}
      className={cn(
        "rounded-xl border bg-card/95 shadow-md backdrop-blur-xs transition-all",
        isSimActive
          ? "border-success ring-2 ring-success/70 shadow-success/20"
          : selected
            ? "border-primary/70 ring-2 ring-primary/40"
            : "border-border/70 hover:border-border",
      )}
    >
      <div className="flex items-center gap-2 border-b border-border/50 px-3 py-2">
        <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-muted/70">
          <Icon className={cn("h-3.5 w-3.5", accentText)} />
        </span>
        <span className="flex-1 truncate text-xs font-semibold tracking-tight">{title}</span>
        {meta.experimental && (
          <span className="rounded bg-warning/15 px-1.5 py-0.5 text-[9px] font-semibold uppercase text-warning">
            exp
          </span>
        )}
        {isSimActive && (
          <span className="h-2 w-2 rounded-full bg-success animate-pulse" title="Active in simulator" />
        )}
      </div>
      <div className="space-y-1.5 px-3 py-2.5 text-xs text-muted-foreground">{children}</div>
    </div>
  );
}

/** One-line prompt preview ("text" or audio filename). */
export function PromptPreview({
  prompt,
}: {
  prompt: { mode: "tts" | "audio"; text?: string; audioFile?: string };
}) {
  if (prompt.mode === "audio") {
    return (
      <p className="flex items-center gap-1.5 truncate text-[11px] text-foreground/80">
        <Volume2 className="h-3 w-3 shrink-0 text-primary" />
        <span className="truncate">{prompt.audioFile || <span className="italic text-muted-foreground">no file</span>}</span>
      </p>
    );
  }
  return <p className="line-clamp-2 text-[11px] italic text-foreground/75">“{prompt.text || "…"}”</p>;
}
