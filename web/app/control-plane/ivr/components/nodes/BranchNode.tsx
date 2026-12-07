"use client";

import { Position, type NodeProps } from "@xyflow/react";
import { NODE_BRANCHES, NODE_META } from "../../ivr.constants";
import type { IvrNode, IvrNodeData } from "../../ivr.types";
import { HandlePin, handleColorFor, NodeShell, PromptPreview } from "./NodeShell";

/** Canvas renderer for any node with named outputs listed in NODE_BRANCHES. */
export function BranchNode({ id, data, selected }: NodeProps<IvrNode>) {
  const branches = NODE_BRANCHES[data.kind] ?? [];

  return (
    <NodeShell nodeId={id} meta={NODE_META[data.kind]} selected={!!selected} title={data.label} width={256}>
      <HandlePin type="target" position={Position.Left} color={handleColorFor(data.kind)} />

      <BranchSummary data={data} />

      <div className="mt-1 space-y-1.5">
        {branches.map((b) => (
          <div
            key={b.id}
            className="relative flex items-center justify-between rounded-lg px-2.5 py-1"
            style={{ backgroundColor: `${b.color}1a` }}
          >
            <span className="font-mono text-[10px] font-semibold uppercase" style={{ color: b.color }}>
              {b.label}
            </span>
            <span className="text-[11px] text-muted-foreground">→</span>
            <HandlePin id={b.id} type="source" position={Position.Right} color={b.color} style={{ right: -18, top: "50%" }} />
          </div>
        ))}
      </div>
    </NodeShell>
  );
}

function BranchSummary({ data }: { data: IvrNodeData }) {
  switch (data.kind) {
    case "queue":
      return (
        <>
          <p className="truncate">
            {data.queue ? (
              <>
                Queue <span className="font-mono font-medium text-foreground">{data.queue}</span>
              </>
            ) : (
              <span className="italic text-warning">No queue selected</span>
            )}
          </p>
          <p className="truncate text-[10px] uppercase tracking-wider text-muted-foreground/70">
            priority {data.priority ?? 0}
            {data.skills?.trim() ? ` · skills ${data.skills}` : ""}
            {data.maxWaitSecs ? ` · max wait ${data.maxWaitSecs}s` : ""}
          </p>
        </>
      );
    case "transfer":
      return (
        <>
          <p className="truncate">
            Route to{" "}
            <span className="font-mono font-medium text-foreground">
              {data.mailbox ? `mailbox ${data.mailbox}` : data.number || data.department || data.extension || "unset"}
            </span>
          </p>
          <p className="text-[10px] uppercase tracking-wider text-muted-foreground/70">
            {data.attended ? "attended" : "blind"} · {data.ringSeconds}s ring
          </p>
        </>
      );
    case "webhook":
      return (
        <>
          <p className="truncate">
            {data.connectorId ? (
              <span className="font-mono text-foreground">Connector #{data.connectorId}</span>
            ) : (
              <span className="italic text-warning">No connector selected</span>
            )}
          </p>
          {data.assign.length > 0 && (
            <p className="truncate text-[11px] text-muted-foreground">
              saves {data.assign.map((a) => a.variable || "?").join(", ")}
            </p>
          )}
        </>
      );
    case "collect":
      return (
        <>
          <PromptPreview prompt={data.prompt} />
          <p className="truncate text-[11px] text-muted-foreground">
            {data.minDigits}–{data.maxDigits} digits →{" "}
            <span className="font-mono text-foreground">${"{"}{data.variable || "?"}{"}"}</span>
          </p>
        </>
      );
    case "business_hours":
      return <p className="text-[11px] text-muted-foreground">Uses the Working Hours schedule. Holiday falls back to closed if unwired.</p>;
    case "ai_agent":
      return (
        <>
          <p className="truncate">
            {data.agentId ? (
              <span className="font-mono text-foreground">Agent #{data.agentId}</span>
            ) : (
              <span className="italic text-warning">No agent selected</span>
            )}
          </p>
          <p className="text-[10px] uppercase tracking-wider text-muted-foreground/70">AI handles the call until hangup</p>
        </>
      );
    case "conference_join":
      return (
        <>
          <PromptPreview prompt={data.roomPrompt} />
          <p className="text-[10px] uppercase tracking-wider text-muted-foreground/70">
            Room number + PIN · {data.tries} {data.tries === 1 ? "try" : "tries"} · stays until hangup
          </p>
        </>
      );
    case "goto_flow":
      return (
        <p className="truncate">
          {data.extension ? (
            <>
              Continue in flow <span className="font-mono font-medium text-foreground">{data.extension}</span>
            </>
          ) : (
            <span className="italic text-warning">No flow selected</span>
          )}
        </p>
      );
    default:
      return null;
  }
}
