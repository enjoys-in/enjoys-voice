"use client";

import { cn } from "@/lib/utils";
import { NODE_META } from "../ivr.constants";
import { useBuilderStore } from "../store/builder.store";
import type { IvrNodeKind } from "../ivr.types";

const GROUPS: { label: string; kinds: IvrNodeKind[] }[] = [
  { label: "Routing & Logic", kinds: ["menu", "condition"] },
  { label: "Voice & Media", kinds: ["play", "voicemail"] },
  { label: "Handoff & Actions", kinds: ["queue", "transfer", "ai_agent", "email", "meeting_join", "conference_join", "hangup"] },
];

export function NodePalette() {
  const addNode = useBuilderStore((s) => s.addNode);
  const readOnly = useBuilderStore((s) => s.readOnly);

  if (readOnly) return null;

  const onDragStart = (e: React.DragEvent, kind: IvrNodeKind) => {
    e.dataTransfer.setData("application/ivr-node", kind);
    e.dataTransfer.effectAllowed = "move";
  };

  return (
    <aside className="w-60 shrink-0 overflow-y-auto border-r border-border/60 bg-sidebar/60 p-3">
      <div className="mb-3">
        <h3 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
          Blocks
        </h3>
        <p className="mt-0.5 text-[11px] text-muted-foreground/75">
          Drag onto canvas or click to add.
        </p>
      </div>

      <div className="space-y-4">
        {GROUPS.map((group) => (
          <div key={group.label} className="space-y-1.5">
            <p className="px-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/70">
              {group.label}
            </p>
            {group.kinds.map((kind) => {
              const meta = NODE_META[kind];
              const Icon = meta.icon;
              const accentText = meta.accent.split(" ")[0];
              return (
                <button
                  key={kind}
                  type="button"
                  draggable
                  onDragStart={(e) => onDragStart(e, kind)}
                  onClick={() => addNode(kind)}
                  className="flex w-full items-start gap-2.5 rounded-xl border border-border/50 bg-card/75 p-2.5 text-left transition-all hover:border-primary/40 hover:bg-accent/50 cursor-grab active:cursor-grabbing"
                >
                  <span className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-muted/70">
                    <Icon className={cn("h-3.5 w-3.5", accentText)} />
                  </span>
                  <span className="min-w-0">
                    <span className="flex items-center gap-1.5">
                      <span className="text-xs font-semibold text-foreground">{meta.title}</span>
                      {meta.experimental && (
                        <span className="rounded bg-warning/15 px-1 py-px text-[8px] font-semibold uppercase text-warning">
                          exp
                        </span>
                      )}
                    </span>
                    <span className="mt-0.5 block text-[11px] leading-tight text-muted-foreground">
                      {meta.description}
                    </span>
                  </span>
                </button>
              );
            })}
          </div>
        ))}
      </div>
    </aside>
  );
}
