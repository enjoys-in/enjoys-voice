/**
 * IVR flow builder — domain types.
 *
 * A flow is a directed graph the IVR runtime walks at call time:
 *   start → (play | menu) → menu branches per DTMF digit → transfer / voicemail / hangup
 *
 * These types are the single source of truth shared by the builder UI and the
 * persistence layer. They map cleanly onto a Postgres `ivr_flows` row where the
 * `{ nodes, edges }` graph is stored as a JSONB column (see ivr.api.ts).
 *
 * NOTE: node-data shapes are declared as `type` aliases (not `interface`) on
 * purpose — React Flow v12's `Node<T>` constrains `T extends Record<string,
 * unknown>`, which interfaces do not satisfy (no implicit index signature) but
 * closed object type aliases do.
 */
import type { Node, Edge } from "@xyflow/react";

// ─── DTMF ───────────────────────────────────────────────

export const DTMF_DIGITS = [
  "1", "2", "3", "4", "5", "6", "7", "8", "9", "0", "*", "#",
] as const;

export type DtmfDigit = (typeof DTMF_DIGITS)[number];

// ─── Node kinds ─────────────────────────────────────────

export const IVR_NODE_KINDS = [
  "start",
  "menu",
  "play",
  "condition",
  "queue",
  "transfer",
  "voicemail",
  "email",
  "ai_agent",
  "meeting_join",
  "webhook",
  "collect",
  "set_variable",
  "business_hours",
  "goto_flow",
  "conference_join",
  "hangup",
] as const;

export type IvrNodeKind = (typeof IVR_NODE_KINDS)[number];

// ─── Condition (if / else matching) ─────────────────────

/** Channel value a condition node can test against. */
export const CONDITION_VARIABLES = [
  "caller_id",
  "dialed_number",
  "last_digit",
  "digits",
  "time_of_day",
  "day_of_week",
  "business_hours",
  "holiday",
  "custom",
] as const;

export type ConditionVariable = (typeof CONDITION_VARIABLES)[number];

/** How the variable is compared to the target value. */
export const CONDITION_OPERATORS = [
  "eq",
  "neq",
  "contains",
  "starts_with",
  "ends_with",
  "regex",
  "in_range",
] as const;

export type ConditionOperator = (typeof CONDITION_OPERATORS)[number];

// ─── Prompt (what the caller hears) ─────────────────────

/**
 * A prompt is either synthesized speech (TTS) or a pre-recorded/uploaded audio
 * file. `audioFile` is the file name served by the API at `/sounds/<file>` and
 * written into the FreeSWITCH-mounted sounds tree at play time.
 */
export type Prompt = {
  mode: "tts" | "audio";
  /** Spoken text when mode = "tts". */
  text?: string;
  /** Uploaded file name when mode = "audio". */
  audioFile?: string;
  /** TTS provider for this prompt only; unset = the flow's voice. */
  provider?: string;
  /** Voice id for this prompt only; unset = the provider's default. */
  voice?: string;
};

export function emptyPrompt(text = ""): Prompt {
  return { mode: "tts", text };
}

// ─── Menu options (digit → branch) ──────────────────────

/**
 * One selectable option on a menu node. Each option owns a React Flow source
 * handle (`id`) so the edge drawn from it encodes "press <digit> → go to the
 * connected node".
 */
export type MenuOption = {
  /** Stable handle id (also the edge sourceHandle). */
  id: string;
  /** Key the caller presses. */
  digit: DtmfDigit;
  /** Human label shown in the UI (e.g. "Sales"). */
  label: string;
};

// ─── Per-kind node data ─────────────────────────────────

export type StartNodeData = {
  kind: "start";
  label: string;
  /** DID / extension that enters this flow. */
  extension: string;
  /** Optional welcome message played once before the first node. */
  greeting: Prompt;
};

export type MenuNodeData = {
  kind: "menu";
  label: string;
  /** The "text to say" prompt played to the caller. */
  prompt: Prompt;
  /** Digits accepted, e.g. "1239". Derived from options but kept editable. */
  validDigits: string;
  /** How many times to replay the prompt when no/invalid input. */
  tries: number;
  /** How long to wait for a key after the prompt finishes (ms). */
  timeoutMs: number;
  /** Optional prompt played on invalid input. */
  invalidPrompt?: Prompt;
  /** Digit → branch options (each owns a source handle). */
  options: MenuOption[];
};

export type PlayNodeData = {
  kind: "play";
  label: string;
  prompt: Prompt;
  /** Allow the caller to interrupt playback by pressing a key. */
  bargeIn: boolean;
};

export type ConditionNodeData = {
  kind: "condition";
  label: string;
  /** Which channel value to test. */
  variable: ConditionVariable;
  /** Channel variable name when `variable` = "custom" (e.g. "vip_caller"). */
  customVariable?: string;
  /** Comparison operator. */
  operator: ConditionOperator;
  /** Target value. For `in_range` use "min,max"; for `regex` a pattern. */
  value: string;
  /** Case-insensitive string comparison. */
  ignoreCase: boolean;
};

/**
 * Puts the caller in a call queue. The flow ends once they are connected or ask
 * for a callback; `timeout` / `unavailable` branches continue it, and a missing
 * branch falls back to the queue's own overflow.
 */
export type QueueNodeData = {
  kind: "queue";
  label: string;
  /** Queue slug. */
  queue: string;
  /** 0-9, higher is served first. */
  priority: number;
  /** Comma-separated skills; an agent needs all of them. */
  skills: string;
  /** 0 = the queue's own max wait. */
  maxWaitSecs: number;
};

export type TransferNodeData = {
  kind: "transfer";
  label: string;
  /** Department id to route to (optional). */
  department?: string;
  /** Specific extension to ring (optional). */
  extension?: string;
  /** Phone number to call through the trunk, billed to the flow's owner (optional). */
  number?: string;
  /** Mailbox to send the caller straight to (optional). */
  mailbox?: string;
  /** Attended (consultative) vs blind transfer. */
  attended: boolean;
  /** Ring timeout before falling through (seconds). */
  ringSeconds: number;
};

export type VoicemailNodeData = {
  kind: "voicemail";
  label: string;
  /** Mailbox owner; defaults to the called extension when empty. */
  mailbox?: string;
  /** Maximum recording length (seconds). */
  maxSeconds: number;
  /** Greeting played before the beep. */
  greeting: Prompt;
};

export type HangupNodeData = {
  kind: "hangup";
  label: string;
};

/**
 * Hands the live call to an AI voice agent. The agent (configured under the AI
 * Agents tab) runs the STT → LLM → TTS loop and converses with the caller. This
 * is a terminal block — the agent owns the call from here.
 */
export type AiAgentNodeData = {
  kind: "ai_agent";
  label: string;
  /** Id of the AI agent to hand the call to ("" until one is picked). */
  agentId: string;
};

/**
 * EXPERIMENTAL — triggers an outbound email via a configured "email" connector
 * when the call reaches this block, then continues. Does nothing if no connector
 * is selected/configured. `to`/`subject`/`body` may reference channel variables
 * like ${caller_id}.
 */
export type EmailNodeData = {
  kind: "email";
  label: string;
  /** Id of the email-type connector used to send ("" until one is picked). */
  connectorId: string;
  /** Recipient address(es), comma-separated. */
  to: string;
  /** Email subject line. */
  subject: string;
  /** Email body (plain text). */
  body: string;
};

/**
 * Handles multi-step collection to bridge a caller to a meeting.
 * If joinType === 'internal', it collects the ID and hits an API for the extension.
 * If joinType === 'external', it plays a menu for provider selection, then bridges directly.
 */
export type MeetingJoinNodeData = {
  kind: "meeting_join";
  label: string;
  joinType: "internal" | "external";
  
  // Used if joinType === 'internal'
  prompt?: Prompt;
  apiUrl?: string;
  method?: "GET" | "POST";

  // Used if joinType === 'external'
  providerPrompt?: Prompt; // e.g. "Press 1 for Zoom, 2 for Google"
  idPrompt?: Prompt;       // e.g. "Enter your meeting ID"
  providers?: {
    digit: string;         // e.g. "1"
    domain: string;        // e.g. "zoomcrc.com"
  }[];
};

/** Maps a response field (dot path, e.g. "customer.name") onto a flow variable. */
export type VariableAssignment = {
  variable: string;
  path: string;
};

/**
 * Calls a "webhook" connector and branches on the outcome (success / failure).
 * `body` is a JSON template with ${var} placeholders; blank sends call facts.
 */
export type WebhookNodeData = {
  kind: "webhook";
  label: string;
  connectorId: string;
  body: string;
  timeoutMs: number;
  assign: VariableAssignment[];
};

/** Collects several digits into `variable`; branches valid (success) / invalid. */
export type CollectNodeData = {
  kind: "collect";
  label: string;
  prompt: Prompt;
  variable: string;
  minDigits: number;
  maxDigits: number;
  /** Key that ends entry early (usually "#"); "" for none. */
  terminator: string;
  /** Wait for the first key after the prompt (ms). */
  timeoutMs: number;
  /** Wait between keys (ms). */
  interDigitMs: number;
  tries: number;
  /** Optional regex the entry must match, e.g. ^\d{10}$ */
  pattern: string;
  invalidPrompt?: Prompt;
};

/** Sets flow variables; each value may reference other ${vars}. */
export type SetVariableNodeData = {
  kind: "set_variable";
  label: string;
  assignments: { variable: string; value: string }[];
};

/** Branches open / closed / holiday on the company schedule (Working Hours tab). */
export type BusinessHoursNodeData = {
  kind: "business_hours";
  label: string;
};

/** Continues the call in another enabled flow (by entry extension); variables carry over. */
export type GotoFlowNodeData = {
  kind: "goto_flow";
  label: string;
  extension: string;
};

/**
 * Lets a phone caller into one of our conference rooms with the room number and
 * PIN shown in the call screen; they stay until hangup. `failed` if they can't.
 */
export type ConferenceJoinNodeData = {
  kind: "conference_join";
  label: string;
  roomPrompt: Prompt;
  pinPrompt: Prompt;
  /** Attempts before taking `failed` (1–5). */
  tries: number;
};

export type IvrNodeData =
  | StartNodeData
  | MenuNodeData
  | PlayNodeData
  | ConditionNodeData
  | QueueNodeData
  | TransferNodeData
  | VoicemailNodeData
  | EmailNodeData
  | AiAgentNodeData
  | MeetingJoinNodeData
  | WebhookNodeData
  | CollectNodeData
  | SetVariableNodeData
  | BusinessHoursNodeData
  | GotoFlowNodeData
  | ConferenceJoinNodeData
  | HangupNodeData;

// ─── React Flow node/edge aliases ───────────────────────

export type StartNode = Node<StartNodeData, "start">;
export type MenuNode = Node<MenuNodeData, "menu">;
export type PlayNode = Node<PlayNodeData, "play">;
export type ConditionNode = Node<ConditionNodeData, "condition">;
export type QueueNode = Node<QueueNodeData, "queue">;
export type TransferNode = Node<TransferNodeData, "transfer">;
export type VoicemailNode = Node<VoicemailNodeData, "voicemail">;
export type EmailNode = Node<EmailNodeData, "email">;
export type AiAgentNode = Node<AiAgentNodeData, "ai_agent">;
export type MeetingJoinNode = Node<MeetingJoinNodeData, "meeting_join">;
export type WebhookNode = Node<WebhookNodeData, "webhook">;
export type CollectNode = Node<CollectNodeData, "collect">;
export type SetVariableNode = Node<SetVariableNodeData, "set_variable">;
export type BusinessHoursNode = Node<BusinessHoursNodeData, "business_hours">;
export type GotoFlowNode = Node<GotoFlowNodeData, "goto_flow">;
export type ConferenceJoinNode = Node<ConferenceJoinNodeData, "conference_join">;
export type HangupNode = Node<HangupNodeData, "hangup">;

export type IvrNode =
  | StartNode
  | MenuNode
  | PlayNode
  | ConditionNode
  | QueueNode
  | TransferNode
  | VoicemailNode
  | EmailNode
  | AiAgentNode
  | MeetingJoinNode
  | WebhookNode
  | CollectNode
  | SetVariableNode
  | BusinessHoursNode
  | GotoFlowNode
  | ConferenceJoinNode
  | HangupNode;

export type IvrEdge = Edge;

// ─── Flow (one IVR "agent") ─────────────────────────────

/**
 * A complete IVR flow ("agent"). `extension` is the entry DID that triggers it.
 * Persisted as one row; `{ nodes, edges }` becomes a JSONB graph column.
 */
export type IvrFlow = {
  id: string;
  name: string;
  extension: string;
  enabled: boolean;
  /** TTS provider for the flow's text prompts; "" = workspace default. */
  ttsProvider?: string;
  /** Voice id for that provider; "" = the provider's default. */
  ttsVoice?: string;
  nodes: IvrNode[];
  edges: IvrEdge[];
  createdAt: string;
  updatedAt: string;
};

/** Lightweight row for list views (no graph payload). */
export type IvrFlowSummary = Pick<
  IvrFlow,
  "id" | "name" | "extension" | "enabled" | "createdAt" | "updatedAt"
> & { nodeCount: number };

// ─── Import / Export ────────────────────────────────────

/**
 * Portable on-disk representation of a flow (builder Export ▸ / Import ▸).
 * Deliberately omits the server-managed fields (`id`, timestamps) so an
 * exported file can be re-imported into any flow without clobbering identity.
 */
export type IvrFlowExport = {
  __type: "enjoys.ivr.flow";
  version: 1;
  name: string;
  extension: string;
  enabled: boolean;
  ttsProvider?: string;
  ttsVoice?: string;
  nodes: IvrNode[];
  edges: IvrEdge[];
};
