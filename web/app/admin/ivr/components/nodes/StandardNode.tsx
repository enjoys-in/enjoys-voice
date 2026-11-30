"use client";

import { Position, type NodeProps } from "@xyflow/react";
import { NODE_META } from "../../ivr.constants";
import type { IvrNode } from "../../ivr.types";
import { useBuilderStore } from "../../store/builder.store";
import { HandlePin, handleColorFor, NodeShell, PromptPreview } from "./NodeShell";

/** Unified canvas renderer for single-output / terminal IVR blocks. */
export function StandardNode({ id, data, selected }: NodeProps<IvrNode>) {
  const flowExt = useBuilderStore((s) => s.extension);
  const meta = NODE_META[data.kind];
  const color = handleColorFor(data.kind);

  const hasInput = data.kind !== "start";
  const hasOutput = meta.output === "next";

  return (
    <NodeShell nodeId={id} meta={meta} selected={!!selected} title={data.label}>
      {hasInput && <HandlePin type="target" position={Position.Left} color={color} />}

      {data.kind === "start" && (
        <>
          <div className="flex items-center justify-between">
            <span>Entry DID</span>
            <span className="rounded bg-success/15 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-success">
              {data.extension || flowExt || "—"}
            </span>
          </div>
          <PromptPreview prompt={data.greeting} />
        </>
      )}

      {data.kind === "play" && (
        <>
          <PromptPreview prompt={data.prompt} />
          {data.bargeIn && (
            <p className="text-[10px] font-medium uppercase tracking-wider text-muted-foreground/70">
              barge-in enabled
            </p>
          )}
        </>
      )}

      {data.kind === "transfer" && (
        <>
          <p className="truncate">
            Route to{" "}
            <span className="font-mono font-medium text-foreground">
              {data.department || data.extension || "unset"}
            </span>
          </p>
          <p className="text-[10px] uppercase tracking-wider text-muted-foreground/70">
            {data.attended ? "attended" : "blind"} · {data.ringSeconds}s ring
          </p>
        </>
      )}

      {data.kind === "voicemail" && (
        <>
          <PromptPreview prompt={data.greeting} />
          <p className="text-[10px] uppercase tracking-wider text-muted-foreground/70">
            mailbox {data.mailbox || "caller ext"} · max {data.maxSeconds}s
          </p>
        </>
      )}

      {data.kind === "email" && (
        <>
          <p className="truncate">
            {data.connectorId ? (
              <>To {data.to || "—"}</>
            ) : (
              <span className="italic text-warning">No connector selected</span>
            )}
          </p>
          {data.subject && <p className="truncate text-[11px]">“{data.subject}”</p>}
        </>
      )}

      {data.kind === "ai_agent" && (
        <>
          <p className="truncate">
            {data.agentId ? (
              <span className="font-mono text-foreground">Agent #{data.agentId}</span>
            ) : (
              <span className="italic text-warning">No agent selected</span>
            )}
          </p>
          <p className="text-[10px] uppercase tracking-wider text-muted-foreground/70">
            AI handles call
          </p>
        </>
      )}

      {data.kind === "meeting_join" && (
        <>
          <p className="capitalize text-foreground/85">{data.joinType} bridge</p>
          <p className="text-[10px] text-muted-foreground/75">
            {data.joinType === "external"
              ? `${data.providers?.length ?? 0} provider(s)`
              : data.apiUrl || "Lookup URL unset"}
          </p>
        </>
      )}

      {data.kind === "set_variable" && (
        <div className="space-y-0.5">
          {data.assignments.length === 0 && <p className="italic text-warning">No variables set</p>}
          {data.assignments.slice(0, 3).map((a, i) => (
            <p key={i} className="truncate font-mono text-[11px]">
              <span className="text-foreground">{a.variable || "?"}</span> = {a.value || "\"\""}
            </p>
          ))}
          {data.assignments.length > 3 && (
            <p className="text-[10px] text-muted-foreground/70">+{data.assignments.length - 3} more</p>
          )}
        </div>
      )}

      {data.kind === "hangup" && (
        <p className="italic text-muted-foreground/80">Disconnects call cleanly.</p>
      )}

      {hasOutput && <HandlePin type="source" position={Position.Right} color={color} />}
    </NodeShell>
  );
}
