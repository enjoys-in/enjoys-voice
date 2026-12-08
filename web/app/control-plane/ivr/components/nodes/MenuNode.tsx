"use client";

import { Position, type NodeProps } from "@xyflow/react";
import { NODE_META } from "../../ivr.constants";
import type { MenuNode as MenuNodeType } from "../../ivr.types";
import { HandlePin, handleColorFor, NodeShell, PromptPreview } from "./NodeShell";

export function MenuNode({ id, data, selected }: NodeProps<MenuNodeType>) {
  const color = handleColorFor("menu");
  return (
    <NodeShell nodeId={id} meta={NODE_META.menu} selected={!!selected} title={data.label} width={256}>
      <HandlePin type="target" position={Position.Left} color={color} />

      <PromptPreview prompt={data.prompt} />
      <p className="text-[10px] uppercase tracking-wider text-muted-foreground/70">
        {data.tries} tries · {Math.round(data.timeoutMs / 1000)}s timeout
      </p>

      <div className="mt-1 space-y-1.5">
        {data.options.length === 0 && (
          <p className="italic text-muted-foreground/60">No key options yet</p>
        )}
        {data.options.map((opt) => (
          <div
            key={opt.id}
            className="relative flex items-center gap-2 rounded-lg border border-border/50 bg-muted/40 px-2 py-1"
          >
            <span className="flex h-5 min-w-5 items-center justify-center rounded bg-sky-500/15 px-1 font-mono text-[11px] font-semibold text-sky-500">
              {opt.digit}
            </span>
            <span className="truncate text-[11px] text-foreground/85">
              {opt.label || <span className="italic text-muted-foreground">Unlabeled</span>}
            </span>
            <HandlePin
              id={opt.id}
              type="source"
              position={Position.Right}
              color={color}
              style={{ right: -18, top: "50%" }}
            />
          </div>
        ))}
      </div>
    </NodeShell>
  );
}
