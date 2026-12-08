/**
 * Top-level IVR builder: toolbar + palette + canvas + inspector / simulator.
 */
"use client";

import "@xyflow/react/dist/style.css";

import { useState } from "react";
import { ReactFlowProvider } from "@xyflow/react";
import { Toolbar } from "./Toolbar";
import { NodePalette } from "./NodePalette";
import { FlowCanvas } from "./FlowCanvas";
import { NodeInspector } from "./NodeInspector";
import { FlowSimulator } from "./FlowSimulator";

export function IvrBuilder({ onBack }: { onBack: () => void }) {
  const [simOpen, setSimOpen] = useState(false);

  return (
    <ReactFlowProvider>
      <div className="flex h-full min-h-0 flex-1 flex-col bg-background">
        <Toolbar
          onBack={onBack}
          simOpen={simOpen}
          onToggleSim={() => setSimOpen((v) => !v)}
        />
        <div className="flex min-h-0 flex-1">
          <NodePalette />
          <FlowCanvas />
          {simOpen ? (
            <FlowSimulator onClose={() => setSimOpen(false)} />
          ) : (
            <NodeInspector />
          )}
        </div>
      </div>
    </ReactFlowProvider>
  );
}
