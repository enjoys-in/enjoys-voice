"use client";

import { Position, type NodeProps } from "@xyflow/react";
import { NODE_META, OPERATOR_LABELS, VARIABLE_LABELS } from "../../ivr.constants";
import type { ConditionNode as ConditionNodeType } from "../../ivr.types";
import { HandlePin, handleColorFor, NodeShell } from "./NodeShell";

export function ConditionNode({ id, data, selected }: NodeProps<ConditionNodeType>) {
  const variable =
    data.variable === "custom"
      ? data.customVariable || "variable"
      : VARIABLE_LABELS[data.variable];

  return (
    <NodeShell nodeId={id} meta={NODE_META.condition} selected={!!selected} title={data.label} width={256}>
      <HandlePin type="target" position={Position.Left} color={handleColorFor("condition")} />

      <p className="rounded-md bg-muted/40 px-2 py-1 leading-snug">
        <span className="font-mono text-foreground">{variable}</span>{" "}
        <span className="text-muted-foreground">{OPERATOR_LABELS[data.operator]}</span>{" "}
        <span className="font-mono text-foreground">{data.value || "…"}</span>
      </p>

      <div className="mt-1 space-y-1.5">
        <div className="relative flex items-center justify-between rounded-lg bg-emerald-500/10 px-2.5 py-1">
          <span className="font-mono text-[10px] font-semibold uppercase text-emerald-500">
            if true
          </span>
          <span className="text-[11px] text-muted-foreground">then →</span>
          <HandlePin
            id="true"
            type="source"
            position={Position.Right}
            color="#10b981"
            style={{ right: -18, top: "50%" }}
          />
        </div>
        <div className="relative flex items-center justify-between rounded-lg bg-rose-500/10 px-2.5 py-1">
          <span className="font-mono text-[10px] font-semibold uppercase text-rose-500">
            else
          </span>
          <span className="text-[11px] text-muted-foreground">otherwise →</span>
          <HandlePin
            id="false"
            type="source"
            position={Position.Right}
            color="#f43f5e"
            style={{ right: -18, top: "50%" }}
          />
        </div>
      </div>
    </NodeShell>
  );
}
