/**
 * IVR builder — static metadata & node factory defaults.
 *
 * Keeps presentation concerns (labels, icons, colors) and the "new node" seed
 * shapes in one place so the palette, canvas and inspector stay consistent.
 */
import {
  PhoneIncoming,
  ListTree,
  Volume2,
  GitBranch,
  PhoneForwarded,
  Voicemail,
  Mail,
  Bot,
  Video,
  Webhook,
  KeyRound,
  Braces,
  Clock,
  Workflow,
  PhoneOff,
  Users,
  Headphones,
  type LucideIcon,
} from "lucide-react";

import {
  emptyPrompt,
  type ConditionOperator,
  type ConditionVariable,
  type DtmfDigit,
  type IvrNodeData,
  type IvrNodeKind,
  type MenuOption,
} from "./ivr.types";

// ─── Palette metadata ───────────────────────────────────

export type NodeMeta = {
  kind: IvrNodeKind;
  title: string;
  description: string;
  icon: LucideIcon;
  /** Tailwind classes for the node accent (border/badge). */
  accent: string;
  /** Whether the user may add this from the palette (start is auto-created). */
  addable: boolean;
  /** Flags a preview/experimental block (shown with an “experimental” badge). */
  experimental?: boolean;
  /**
   * How the block leaves: one `next` edge, named `branches` (NODE_BRANCHES),
   * `terminal` (ends the call), or `custom` handles (menu options, condition).
   */
  output: "next" | "branches" | "terminal" | "custom";
};

export const NODE_META: Record<IvrNodeKind, NodeMeta> = {
  start: {
    kind: "start",
    title: "Start",
    description: "Entry point — the extension that triggers this flow.",
    icon: PhoneIncoming,
    accent: "text-emerald-500 border-emerald-500/40",
    addable: false,
    output: "next",
  },
  menu: {
    kind: "menu",
    title: "Menu",
    description: "Play a prompt and route by the digit the caller presses.",
    icon: ListTree,
    accent: "text-sky-500 border-sky-500/40",
    addable: true,
    output: "custom",
  },
  play: {
    kind: "play",
    title: "Play message",
    description: "Speak text or play an audio file, then continue.",
    icon: Volume2,
    accent: "text-violet-500 border-violet-500/40",
    addable: true,
    output: "next",
  },
  condition: {
    kind: "condition",
    title: "Condition",
    description: "Branch if/else by matching a value (caller id, time, digits…).",
    icon: GitBranch,
    accent: "text-indigo-500 border-indigo-500/40",
    addable: true,
    output: "custom",
  },
  queue: {
    kind: "queue",
    title: "Queue",
    description: "Hold the caller in a call queue until an agent answers.",
    icon: Headphones,
    accent: "text-sky-600 border-sky-600/40",
    addable: true,
    output: "branches",
  },
  transfer: {
    kind: "transfer",
    title: "Transfer",
    description: "Ring a department, extension or phone number, or go to a mailbox; attended announces the caller first.",
    icon: PhoneForwarded,
    accent: "text-amber-500 border-amber-500/40",
    addable: true,
    output: "branches",
  },
  voicemail: {
    kind: "voicemail",
    title: "Voicemail",
    description: "Record a message to a mailbox.",
    icon: Voicemail,
    accent: "text-pink-500 border-pink-500/40",
    addable: true,
    output: "terminal",
  },
  email: {
    kind: "email",
    title: "Send email",
    description: "Trigger an email via a connector (subject, body, to).",
    icon: Mail,
    accent: "text-teal-500 border-teal-500/40",
    addable: true,
    output: "next",
    experimental: true,
  },
  ai_agent: {
    kind: "ai_agent",
    title: "AI agent",
    description: "Hand the call to an AI voice agent that talks with the caller.",
    icon: Bot,
    accent: "text-cyan-500 border-cyan-500/40",
    addable: true,
    output: "branches",
  },
  meeting_join: {
    kind: "meeting_join",
    title: "Join meeting",
    description: "Collect a meeting ID/provider and bridge the caller into it.",
    icon: Video,
    accent: "text-fuchsia-500 border-fuchsia-500/40",
    addable: true,
    output: "next",
    experimental: true,
  },
  webhook: {
    kind: "webhook",
    title: "Webhook",
    description: "Call an API via a webhook connector, save response fields, branch on result.",
    icon: Webhook,
    accent: "text-orange-500 border-orange-500/40",
    addable: true,
    output: "branches",
  },
  collect: {
    kind: "collect",
    title: "Collect input",
    description: "Collect several digits (account number, PIN) into a variable.",
    icon: KeyRound,
    accent: "text-lime-500 border-lime-500/40",
    addable: true,
    output: "branches",
  },
  set_variable: {
    kind: "set_variable",
    title: "Set variable",
    description: "Store values (text or ${vars}) for later prompts, conditions and webhooks.",
    icon: Braces,
    accent: "text-slate-500 border-slate-500/40",
    addable: true,
    output: "next",
  },
  business_hours: {
    kind: "business_hours",
    title: "Business hours",
    description: "Branch on the company schedule: open, closed or holiday.",
    icon: Clock,
    accent: "text-yellow-500 border-yellow-500/40",
    addable: true,
    output: "branches",
  },
  goto_flow: {
    kind: "goto_flow",
    title: "Go to flow",
    description: "Continue the call in another flow (shared menus); variables carry over.",
    icon: Workflow,
    accent: "text-blue-500 border-blue-500/40",
    addable: true,
    output: "branches",
  },
  conference_join: {
    kind: "conference_join",
    title: "Join conference",
    description: "Let a phone caller into a conference room with its room number and PIN.",
    icon: Users,
    accent: "text-emerald-500 border-emerald-500/40",
    addable: true,
    output: "branches",
  },
  hangup: {
    kind: "hangup",
    title: "Hang up",
    description: "End the call.",
    icon: PhoneOff,
    accent: "text-rose-500 border-rose-500/40",
    addable: true,
    output: "terminal",
  },
};

/** Palette order (start excluded — it is created with the flow). */
export const PALETTE_KINDS: IvrNodeKind[] = [
  "menu",
  "collect",
  "play",
  "condition",
  "business_hours",
  "set_variable",
  "queue",
  "transfer",
  "voicemail",
  "email",
  "webhook",
  "ai_agent",
  "meeting_join",
  "conference_join",
  "goto_flow",
  "hangup",
];

// ─── Named output branches ──────────────────────────────

export type NodeBranch = { id: string; label: string; color: string };

/**
 * Nodes with named outputs. The id is the edge sourceHandle the runtime follows,
 * so it must match the Go IVR runner (server/internal/engine/ivr). Kinds listed here render with BranchNode
 * and get one simulator button per branch.
 */
export const NODE_BRANCHES: Partial<Record<IvrNodeKind, NodeBranch[]>> = {
  webhook: [
    { id: "success", label: "success", color: "#10b981" },
    { id: "failure", label: "failure", color: "#f43f5e" },
  ],
  collect: [
    { id: "success", label: "valid", color: "#10b981" },
    { id: "invalid", label: "invalid", color: "#f43f5e" },
  ],
  business_hours: [
    { id: "open", label: "open", color: "#10b981" },
    { id: "closed", label: "closed", color: "#f43f5e" },
    { id: "holiday", label: "holiday", color: "#f59e0b" },
  ],
  queue: [
    { id: "timeout", label: "if nobody answers in time", color: "#f59e0b" },
    { id: "unavailable", label: "if closed / no agents", color: "#f43f5e" },
  ],
  transfer: [{ id: "unavailable", label: "if no answer", color: "#f59e0b" }],
  goto_flow: [{ id: "unavailable", label: "if unavailable", color: "#f59e0b" }],
  ai_agent: [{ id: "unavailable", label: "if unavailable", color: "#f59e0b" }],
  conference_join: [{ id: "failed", label: "if not admitted", color: "#f43f5e" }],
};

// ─── Condition labels (display) ─────────────────────

export const VARIABLE_LABELS: Record<ConditionVariable, string> = {
  caller_id: "Caller ID",
  dialed_number: "Dialed number",
  last_digit: "Last digit",
  digits: "Collected digits",
  time_of_day: "Time of day",
  day_of_week: "Day of week",
  business_hours: "Business hours (open / closed / holiday)",
  holiday: "Holiday today (true / false)",
  custom: "Flow variable",
};

export const OPERATOR_LABELS: Record<ConditionOperator, string> = {
  eq: "equals",
  neq: "not equals",
  contains: "contains",
  starts_with: "starts with",
  ends_with: "ends with",
  regex: "matches regex",
  in_range: "in range",
};

// ─── Defaults ───────────────────────────────────────────

export const DEFAULT_TRIES = 2;
export const DEFAULT_TIMEOUT_MS = 7000;
export const DEFAULT_RING_SECONDS = 30;
export const DEFAULT_VOICEMAIL_MAX_SECONDS = 120;
export const DEFAULT_WEBHOOK_TIMEOUT_MS = 5000;

let optionSeq = 0;
export function makeMenuOption(digit: DtmfDigit, label = ""): MenuOption {
  optionSeq += 1;
  return { id: `opt_${Date.now().toString(36)}_${optionSeq}`, digit, label };
}

/**
 * Seed data for a freshly-dropped node of the given kind. The `start` kind is
 * only created once per flow (by the store) and carries the flow's extension.
 */
export function defaultNodeData(kind: IvrNodeKind, extension = ""): IvrNodeData {
  switch (kind) {
    case "start":
      return {
        kind: "start",
        label: "Start",
        extension,
        greeting: emptyPrompt("Welcome to Enjoys Voice."),
      };
    case "menu":
      return {
        kind: "menu",
        label: "Main menu",
        prompt: emptyPrompt("Press 1 for Sales. Press 2 for Support."),
        validDigits: "12",
        tries: DEFAULT_TRIES,
        timeoutMs: DEFAULT_TIMEOUT_MS,
        options: [makeMenuOption("1", "Sales"), makeMenuOption("2", "Support")],
      };
    case "play":
      return {
        kind: "play",
        label: "Play message",
        prompt: emptyPrompt("Thank you for calling."),
        bargeIn: true,
      };
    case "condition":
      return {
        kind: "condition",
        label: "Condition",
        variable: "caller_id",
        operator: "contains",
        value: "",
        ignoreCase: true,
      };
    case "queue":
      return {
        kind: "queue",
        label: "Queue",
        queue: "",
        priority: 0,
        skills: "",
        maxWaitSecs: 0,
      };
    case "transfer":
      return {
        kind: "transfer",
        label: "Transfer",
        attended: false,
        ringSeconds: DEFAULT_RING_SECONDS,
      };
    case "voicemail":
      return {
        kind: "voicemail",
        label: "Voicemail",
        maxSeconds: DEFAULT_VOICEMAIL_MAX_SECONDS,
        greeting: emptyPrompt("Please leave a message after the tone."),
      };
    case "email":
      return {
        kind: "email",
        label: "Send email",
        connectorId: "",
        to: "",
        subject: "New IVR call",
        body: "A caller reached this step in the IVR flow.",
      };
    case "ai_agent":
      return {
        kind: "ai_agent",
        label: "AI agent",
        agentId: "",
      };
    case "meeting_join":
      return {
        kind: "meeting_join",
        label: "Join meeting",
        joinType: "external",
        providerPrompt: emptyPrompt("Press 1 for Zoom, 2 for Google Meet."),
        idPrompt: emptyPrompt("Enter your meeting ID, followed by the pound key."),
        providers: [
          { digit: "1", domain: "zoomcrc.com" },
          { digit: "2", domain: "meet.google.com" },
        ],
      };
    case "webhook":
      return {
        kind: "webhook",
        label: "Webhook",
        connectorId: "",
        body: "",
        timeoutMs: DEFAULT_WEBHOOK_TIMEOUT_MS,
        assign: [],
      };
    case "collect":
      return {
        kind: "collect",
        label: "Collect input",
        prompt: emptyPrompt("Please enter your account number, followed by the pound key."),
        variable: "account",
        minDigits: 4,
        maxDigits: 10,
        terminator: "#",
        timeoutMs: 8000,
        interDigitMs: 3000,
        tries: DEFAULT_TRIES,
        pattern: "",
        invalidPrompt: emptyPrompt("Sorry, that number was not valid."),
      };
    case "set_variable":
      return {
        kind: "set_variable",
        label: "Set variable",
        assignments: [{ variable: "", value: "" }],
      };
    case "business_hours":
      return { kind: "business_hours", label: "Business hours" };
    case "goto_flow":
      return { kind: "goto_flow", label: "Go to flow", extension: "" };
    case "conference_join":
      return {
        kind: "conference_join",
        label: "Join conference",
        roomPrompt: emptyPrompt("Please enter the conference room number, followed by the pound key."),
        pinPrompt: emptyPrompt("Please enter the conference PIN, followed by the pound key."),
        tries: DEFAULT_TRIES,
      };
    case "hangup":
      return { kind: "hangup", label: "Hang up" };
  }
}
