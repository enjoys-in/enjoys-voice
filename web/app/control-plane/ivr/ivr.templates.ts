/**
 * Starter IVR menu templates and lightweight graph validation helpers.
 */
import { defaultNodeData, makeMenuOption } from "./ivr.constants";
import type { IvrEdge, IvrFlow, IvrNode, IvrNodeKind } from "./ivr.types";

export type IvrTemplateId = "blank" | "receptionist" | "after_hours" | "ai_concierge" | "support_queue";

export type IvrTemplateMeta = {
  id: IvrTemplateId;
  title: string;
  description: string;
  tags: string[];
};

export const IVR_TEMPLATES: IvrTemplateMeta[] = [
  {
    id: "receptionist",
    title: "Receptionist Menu",
    description: "Greeting + press 1 for Sales, 2 for Support, 0 for Voicemail.",
    tags: ["DTMF", "Transfer", "Voicemail"],
  },
  {
    id: "after_hours",
    title: "Business Hours Router",
    description: "Route 9–5 callers to a menu and after-hours callers to voicemail.",
    tags: ["Schedule", "Condition"],
  },
  {
    id: "ai_concierge",
    title: "AI Concierge + Fallback",
    description: "Offer an AI voice assistant on key 1 or a live agent on key 2.",
    tags: ["AI Agent", "Menu"],
  },
  {
    id: "support_queue",
    title: "Support queue with callback",
    description: "Greeting, then the support queue; voicemail if nobody answers, a closed message if no agents.",
    tags: ["Queue", "Voicemail"],
  },
  {
    id: "blank",
    title: "Blank Flow",
    description: "Start with a single entry block and build from scratch.",
    tags: ["Custom"],
  },
];

function node(
  id: string,
  kind: IvrNodeKind,
  x: number,
  y: number,
  patch: Record<string, unknown> = {},
): IvrNode {
  const base = defaultNodeData(kind);
  return {
    id,
    type: kind,
    position: { x, y },
    data: { ...base, ...patch },
    ...(kind === "start" ? { deletable: false } : {}),
  } as IvrNode;
}

function edge(source: string, target: string, sourceHandle?: string): IvrEdge {
  return {
    id: `e_${source}_${sourceHandle ?? "out"}_${target}`,
    source,
    target,
    ...(sourceHandle ? { sourceHandle } : {}),
  };
}

export function buildFlowFromTemplate(
  flowId: string,
  templateId: IvrTemplateId,
  name: string,
  extension: string,
): IvrFlow {
  const now = new Date().toISOString();
  const prefix = Date.now().toString(36);
  const startId = `n_start_${prefix}`;
  const start = node(startId, "start", 60, 180, { extension });

  if (templateId === "blank") {
    return { id: flowId, name, extension, enabled: true, nodes: [start], edges: [], createdAt: now, updatedAt: now };
  }

  if (templateId === "receptionist") {
    const opt1 = makeMenuOption("1", "Sales");
    const opt2 = makeMenuOption("2", "Support");
    const opt0 = makeMenuOption("0", "Voicemail");
    const menuId = `n_menu_${prefix}`;
    const salesId = `n_sales_${prefix}`;
    const supId = `n_sup_${prefix}`;
    const vmId = `n_vm_${prefix}`;

    return {
      id: flowId,
      name,
      extension,
      enabled: true,
      nodes: [
        start,
        node(menuId, "menu", 340, 140, {
          label: "Main Menu",
          prompt: { mode: "tts", text: "Press 1 for Sales, 2 for Support, or 0 to leave a voicemail." },
          validDigits: "120",
          options: [opt1, opt2, opt0],
        }),
        node(salesId, "transfer", 660, 40, { label: "Sales Team", department: "sales", extension: "1001" }),
        node(supId, "transfer", 660, 180, { label: "Support Desk", department: "support", extension: "1002" }),
        node(vmId, "voicemail", 660, 320, { label: "General Mailbox" }),
      ],
      edges: [
        edge(startId, menuId),
        edge(menuId, salesId, opt1.id),
        edge(menuId, supId, opt2.id),
        edge(menuId, vmId, opt0.id),
      ],
      createdAt: now,
      updatedAt: now,
    };
  }

  if (templateId === "after_hours") {
    const opt1 = makeMenuOption("1", "Sales");
    const opt2 = makeMenuOption("2", "Support");
    const condId = `n_cond_${prefix}`;
    const menuId = `n_menu_${prefix}`;
    const salesId = `n_sales_${prefix}`;
    const supId = `n_sup_${prefix}`;
    const closedId = `n_play_${prefix}`;
    const vmId = `n_vm_${prefix}`;

    return {
      id: flowId,
      name,
      extension,
      enabled: true,
      nodes: [
        start,
        node(condId, "condition", 330, 170, {
          label: "Open 9–5?",
          variable: "time_of_day",
          operator: "in_range",
          value: "09:00,17:00",
        }),
        node(menuId, "menu", 630, 60, {
          label: "Daytime Menu",
          validDigits: "12",
          options: [opt1, opt2],
        }),
        node(salesId, "transfer", 930, 10, { label: "Sales", extension: "1001" }),
        node(supId, "transfer", 930, 140, { label: "Support", extension: "1002" }),
        node(closedId, "play", 630, 290, {
          label: "After Hours Msg",
          prompt: { mode: "tts", text: "Our office is currently closed. Please leave a message." },
          bargeIn: false,
        }),
        node(vmId, "voicemail", 930, 290, { label: "After Hours VM" }),
      ],
      edges: [
        edge(startId, condId),
        edge(condId, menuId, "true"),
        edge(condId, closedId, "false"),
        edge(menuId, salesId, opt1.id),
        edge(menuId, supId, opt2.id),
        edge(closedId, vmId),
      ],
      createdAt: now,
      updatedAt: now,
    };
  }

  if (templateId === "support_queue") {
    const greetId = `n_greet_${prefix}`;
    const queueId = `n_queue_${prefix}`;
    const vmId = `n_vm_${prefix}`;
    const closedId = `n_closed_${prefix}`;
    const byeId = `n_bye_${prefix}`;

    return {
      id: flowId,
      name,
      extension,
      enabled: true,
      nodes: [
        start,
        node(greetId, "play", 340, 170, {
          label: "Greeting",
          prompt: { mode: "tts", text: "Thank you for calling support. Please hold for the next available agent." },
          bargeIn: false,
        }),
        node(queueId, "queue", 640, 150, { label: "Support Queue", queue: "support", priority: 0 }),
        node(vmId, "voicemail", 960, 60, { label: "Support Mailbox", mailbox: "1001" }),
        node(closedId, "play", 960, 260, {
          label: "Closed Msg",
          prompt: { mode: "tts", text: "We are closed. Please call again during business hours." },
          bargeIn: false,
        }),
        node(byeId, "hangup", 1260, 260, { label: "Hang up" }),
      ],
      edges: [
        edge(startId, greetId),
        edge(greetId, queueId),
        edge(queueId, vmId, "timeout"),
        edge(queueId, closedId, "unavailable"),
        edge(closedId, byeId),
      ],
      createdAt: now,
      updatedAt: now,
    };
  }

  // ai_concierge
  const opt1 = makeMenuOption("1", "AI Assistant");
  const opt2 = makeMenuOption("2", "Live Agent");
  const menuId = `n_menu_${prefix}`;
  const aiId = `n_ai_${prefix}`;
  const xferId = `n_xfer_${prefix}`;

  return {
    id: flowId,
    name,
    extension,
    enabled: true,
    nodes: [
      start,
      node(menuId, "menu", 340, 150, {
        label: "Triage Menu",
        prompt: { mode: "tts", text: "Press 1 to speak with our AI assistant, or 2 for a live representative." },
        validDigits: "12",
        options: [opt1, opt2],
      }),
      node(aiId, "ai_agent", 660, 70, { label: "AI Receptionist" }),
      node(xferId, "transfer", 660, 240, { label: "Agent Queue", extension: "1001" }),
    ],
    edges: [
      edge(startId, menuId),
      edge(menuId, aiId, opt1.id),
      edge(menuId, xferId, opt2.id),
    ],
    createdAt: now,
    updatedAt: now,
  };
}

export type FlowIssue = { nodeId: string; message: string };

/** Lightweight structural validation surfaced in the builder toolbar. */
export function validateIvrFlow(nodes: IvrNode[], edges: IvrEdge[]): FlowIssue[] {
  const issues: FlowIssue[] = [];
  const hasOut = (nodeId: string, handle?: string) =>
    edges.some((e) => e.source === nodeId && (handle ? e.sourceHandle === handle : true));

  for (const n of nodes) {
    const d = n.data;
    if (d.kind === "start") {
      if (!d.extension.trim()) issues.push({ nodeId: n.id, message: "Start block needs an entry extension." });
      if (!hasOut(n.id)) issues.push({ nodeId: n.id, message: "Connect Start to your first block." });
    } else if (d.kind === "menu") {
      if (d.options.length === 0) {
        issues.push({ nodeId: n.id, message: `"${d.label}" has no DTMF options.` });
      }
      for (const opt of d.options) {
        if (!hasOut(n.id, opt.id)) {
          issues.push({ nodeId: n.id, message: `"${d.label}" key [${opt.digit}] is unwired.` });
        }
      }
    } else if (d.kind === "condition") {
      if (!hasOut(n.id, "true") || !hasOut(n.id, "false")) {
        issues.push({ nodeId: n.id, message: `"${d.label}" needs both true & false branches wired.` });
      }
    } else if (d.kind === "transfer" && !d.department?.trim() && !d.extension?.trim()) {
      issues.push({ nodeId: n.id, message: `"${d.label}" needs a department or extension.` });
    } else if (d.kind === "queue" && !d.queue?.trim()) {
      issues.push({ nodeId: n.id, message: `"${d.label}" needs a queue.` });
    } else if (d.kind === "ai_agent" && !d.agentId) {
      issues.push({ nodeId: n.id, message: `"${d.label}" has no AI agent selected.` });
    }
  }
  return issues;
}
