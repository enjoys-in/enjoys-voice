"use client";

import { useEffect, useState } from "react";
import { PhoneCall, RotateCcw, X, CheckCircle2, ArrowRight } from "lucide-react";
import { Button } from "@/components/ui/button";
import { StatusBadge } from "@/app/components/ui/saas-kit";
import { cn } from "@/lib/utils";
import { useBuilderStore } from "../store/builder.store";
import { NODE_BRANCHES, NODE_META, OPERATOR_LABELS, VARIABLE_LABELS } from "../ivr.constants";
import type { IvrNode } from "../ivr.types";

type TraceStep = { id: string; title: string; detail: string };
const KEYPAD = ["1", "2", "3", "4", "5", "6", "7", "8", "9", "*", "0", "#"] as const;

function promptText(p: { mode: "tts" | "audio"; text?: string; audioFile?: string }) {
  return p.mode === "audio"
    ? `[Audio] ${p.audioFile || "no file selected"}`
    : p.text || "(silent prompt)";
}

/** Interactive DTMF & branch simulator docked inside the IVR builder. */
export function FlowSimulator({ onClose }: { onClose: () => void }) {
  const nodes = useBuilderStore((s) => s.nodes);
  const edges = useBuilderStore((s) => s.edges);
  const setSimNode = useBuilderStore((s) => s.setSimNode);
  const selectNode = useBuilderStore((s) => s.selectNode);
  const flowExt = useBuilderStore((s) => s.extension);

  const [currentId, setCurrentId] = useState<string | null>(null);
  const [trace, setTrace] = useState<TraceStep[]>([]);
  const [ended, setEnded] = useState<string | null>(null);

  const findNode = (id: string | null) => nodes.find((n) => n.id === id) ?? null;

  const describeStep = (n: IvrNode): string => {
    const d = n.data;
    switch (d.kind) {
      case "start":
        return `Answered ext ${d.extension || flowExt || "—"} · ${promptText(d.greeting)}`;
      case "menu":
        return promptText(d.prompt);
      case "play":
        return promptText(d.prompt);
      case "condition":
        return `Check ${d.variable === "custom" ? d.customVariable || "var" : VARIABLE_LABELS[d.variable]} ${OPERATOR_LABELS[d.operator]} "${d.value}"`;
      case "queue":
        return d.queue
          ? `Queue ${d.queue} · priority ${d.priority ?? 0}${d.skills?.trim() ? ` · needs ${d.skills}` : ""} — pick an outcome`
          : "No queue selected";
      case "transfer":
        return `Transfer (${d.attended ? "attended" : "blind"}) → ${d.department || d.extension || "unset"}`;
      case "voicemail":
        return `Voicemail box ${d.mailbox || "caller"} · ${promptText(d.greeting)}`;
      case "email":
        return `Send email to ${d.to || "unset"}`;
      case "ai_agent":
        return d.agentId ? `Connected to AI Agent #${d.agentId}` : "No AI agent configured";
      case "meeting_join":
        return `Bridge into ${d.joinType} meeting`;
      case "webhook":
        return d.connectorId ? `Call webhook connector #${d.connectorId}` : "No webhook connector selected";
      case "goto_flow":
        return d.extension ? `Continue in flow ${d.extension} (not simulated here)` : "No flow selected";
      case "conference_join":
        return `${promptText(d.roomPrompt)} · then the PIN (${d.tries} tries) — pick "if not admitted" to simulate a failure`;
      case "business_hours":
        return "Check company schedule — pick the branch to simulate";
      case "set_variable":
        return d.assignments.map((a) => `${a.variable || "?"} = ${a.value}`).join(", ") || "No variables set";
      case "collect":
        return `${promptText(d.prompt)} · saves ${d.minDigits}-${d.maxDigits} digits to \${${d.variable || "?"}}`;
      case "hangup":
        return "Call disconnected.";
    }
  };

  const enterNode = (nodeId: string, prevTrace: TraceStep[]) => {
    const target = findNode(nodeId);
    if (!target) {
      setEnded("Target block not found.");
      setSimNode(null);
      return;
    }
    const step: TraceStep = {
      id: `${target.id}_${prevTrace.length}`,
      title: `${NODE_META[target.data.kind].title}: ${target.data.label}`,
      detail: describeStep(target),
    };
    const nextTrace = [...prevTrace, step];
    setTrace(nextTrace);
    setCurrentId(target.id);
    setSimNode(target.id);
    selectNode(target.id);

    if (NODE_META[target.data.kind].output === "terminal") {
      setEnded(`Finished at ${target.data.label}`);
    } else {
      setEnded(null);
    }
  };

  const restart = () => {
    const start = nodes.find((n) => n.type === "start");
    if (!start) return;
    enterNode(start.id, []);
  };

  useEffect(() => {
    restart();
    return () => setSimNode(null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const current = findNode(currentId);
  const branches = current ? NODE_BRANCHES[current.data.kind] : undefined;

  const followEdge = (handle?: string, note?: string) => {
    if (!current) return;
    const match = edges.find(
      (e) => e.source === current.id && (handle ? e.sourceHandle === handle : true),
    );
    const updated = note
      ? [...trace, { id: `act_${trace.length}`, title: note, detail: match ? "Routing…" : "No connection" }]
      : trace;
    if (!match) {
      setTrace(updated);
      setEnded(
        current.data.kind === "queue"
          ? "No branch wired — the queue's own overflow (or a goodbye) applies."
          : "Flow stopped — no outgoing edge wired.",
      );
      return;
    }
    enterNode(match.target, updated);
  };

  const pressDigit = (digit: string) => {
    if (!current || current.data.kind !== "menu") return;
    const opt = current.data.options.find((o) => o.digit === digit);
    if (!opt) {
      setTrace((t) => [...t, { id: `inv_${t.length}`, title: `Pressed [${digit}]`, detail: "Invalid digit — prompt replays" }]);
      return;
    }
    followEdge(opt.id, `Pressed [${digit}] ${opt.label}`);
  };

  return (
    <div className="flex w-80 shrink-0 flex-col border-l border-border/60 bg-card/95 backdrop-blur-md">
      <div className="flex items-center justify-between border-b border-border/60 px-3.5 py-2.5">
        <div className="flex items-center gap-2">
          <PhoneCall className="h-4 w-4 text-success" />
          <span className="text-sm font-semibold">Call Simulator</span>
          <StatusBadge label={ended ? "Ended" : "Active"} tone={ended ? "neutral" : "success"} dot={!ended} />
        </div>
        <div className="flex items-center gap-1">
          <Button variant="ghost" size="icon-xs" onClick={restart} title="Restart simulation">
            <RotateCcw className="h-3.5 w-3.5" />
          </Button>
          <Button variant="ghost" size="icon-xs" onClick={onClose} title="Close simulator">
            <X className="h-3.5 w-3.5" />
          </Button>
        </div>
      </div>

      {/* Call trace */}
      <div className="flex-1 space-y-2 overflow-y-auto p-3">
        {trace.map((step) => (
          <div key={step.id} className="rounded-lg border border-border/50 bg-background/60 p-2.5 text-xs">
            <p className="font-medium text-foreground">{step.title}</p>
            <p className="mt-0.5 text-muted-foreground">{step.detail}</p>
          </div>
        ))}
        {ended && (
          <div className="flex items-center gap-2 rounded-lg border border-success/25 bg-success/10 p-2.5 text-xs text-success">
            <CheckCircle2 className="h-4 w-4 shrink-0" />
            <span>{ended}</span>
          </div>
        )}
      </div>

      {/* Interactive controls for current node */}
      {!ended && current && (
        <div className="border-t border-border/60 bg-muted/20 p-3 space-y-2.5">
          {current.data.kind === "menu" && (
            <>
              <p className="text-[11px] font-medium text-muted-foreground">Press DTMF key</p>
              <div className="grid grid-cols-3 gap-1.5">
                {KEYPAD.map((k) => {
                  const opt = current.data.kind === "menu"
                    ? current.data.options.find((o) => o.digit === k)
                    : undefined;
                  return (
                    <button
                      key={k}
                      type="button"
                      onClick={() => pressDigit(k)}
                      className={cn(
                        "flex flex-col items-center justify-center rounded-lg border py-1.5 text-xs transition-colors",
                        opt
                          ? "border-sky-500/40 bg-sky-500/12 font-semibold text-sky-400 hover:bg-sky-500/20"
                          : "border-border/50 bg-card/60 text-muted-foreground hover:bg-muted/60",
                      )}
                    >
                      <span className="font-mono text-sm">{k}</span>
                      {opt && <span className="max-w-full truncate px-1 text-[9px]">{opt.label || "Option"}</span>}
                    </button>
                  );
                })}
              </div>
            </>
          )}

          {current.data.kind === "condition" && (
            <div className="grid grid-cols-2 gap-2">
              <Button size="sm" variant="outline" className="border-success/30 text-success" onClick={() => followEdge("true", "Condition matched")}>
                True branch
              </Button>
              <Button size="sm" variant="outline" className="border-destructive/30 text-destructive" onClick={() => followEdge("false", "Condition false")}>
                Else branch
              </Button>
            </div>
          )}

          {current.data.kind === "queue" && (
            <div className="grid grid-cols-2 gap-2">
              <Button
                size="sm"
                variant="outline"
                className="border-success/30 text-success"
                onClick={() => {
                  setTrace((t) => [...t, { id: `q_${t.length}`, title: "Agent answered", detail: "Caller connected to an agent" }]);
                  setEnded("Connected to an agent — flow ends.");
                }}
              >
                connected
              </Button>
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  setTrace((t) => [...t, { id: `q_${t.length}`, title: "Callback requested", detail: "Caller pressed 1 and keeps their place" }]);
                  setEnded("Callback requested — flow ends.");
                }}
              >
                callback
              </Button>
            </div>
          )}

          {branches && (
            <div className="grid grid-cols-2 gap-2">
              {branches.map((b) => (
                <Button
                  key={b.id}
                  size="sm"
                  variant="outline"
                  style={{ borderColor: `${b.color}55`, color: b.color }}
                  onClick={() => followEdge(b.id, `Took "${b.label}"`)}
                >
                  {b.label}
                </Button>
              ))}
            </div>
          )}

          {NODE_META[current.data.kind].output === "next" && (
            <Button size="sm" className="w-full" onClick={() => followEdge()}>
              Next step <ArrowRight className="ml-1.5 h-3.5 w-3.5" />
            </Button>
          )}
        </div>
      )}
    </div>
  );
}
