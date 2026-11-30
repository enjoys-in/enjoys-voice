/**
 * IVR flow — RUNTIME types.
 *
 * These mirror the builder's domain types (web/app/admin/ivr/ivr.types.ts) but
 * are deliberately decoupled and lenient: the graph is read back from the shared
 * Postgres `ivr_flows.graph` JSONB column (written by the Go API), so every field
 * is treated as untrusted input. The interpreter (flow-runner.ts) walks this
 * shape at call time.
 *
 * The stored graph is `{ nodes: ReactFlowNode[], edges: ReactFlowEdge[] }` where
 * each node is `{ id, type, position, data:{ kind, … } }` and each edge is
 * `{ id, source, target, sourceHandle?, targetHandle? }`. A menu option owns a
 * source handle whose id equals the edge's `sourceHandle`, encoding
 * "press <digit> → go to <target>".
 */

export type IvrNodeKind =
  | 'start'
  | 'menu'
  | 'play'
  | 'condition'
  | 'transfer'
  | 'voicemail'
  | 'email'
  | 'meeting_join'
  | 'webhook'
  | 'collect'
  | 'set_variable'
  | 'business_hours'
  | 'goto_flow'
  | 'ai_agent'
  | 'conference_join'
  | 'hangup';

/** What the caller hears: synthesized speech or a pre-uploaded audio file. */
export interface Prompt {
  mode: 'tts' | 'audio';
  /** Spoken text when mode = "tts". */
  text?: string;
  /** Uploaded file name (bare, no path) when mode = "audio". */
  audioFile?: string;
}

/** One menu choice. `id` is the React Flow source-handle = the edge sourceHandle. */
export interface MenuOption {
  id: string;
  digit: string;
  label?: string;
}

export interface StartNodeData {
  kind: 'start';
  label?: string;
  extension?: string;
  greeting?: Prompt;
}

export interface MenuNodeData {
  kind: 'menu';
  label?: string;
  prompt?: Prompt;
  /** Digits accepted, e.g. "1239". */
  validDigits?: string;
  tries?: number;
  timeoutMs?: number;
  invalidPrompt?: Prompt;
  options?: MenuOption[];
}

export interface PlayNodeData {
  kind: 'play';
  label?: string;
  prompt?: Prompt;
  bargeIn?: boolean;
}

export type ConditionVariable =
  | 'caller_id'
  | 'dialed_number'
  | 'last_digit'
  | 'digits'
  | 'time_of_day'
  | 'day_of_week'
  | 'custom';

export type ConditionOperator =
  | 'eq'
  | 'neq'
  | 'contains'
  | 'starts_with'
  | 'ends_with'
  | 'regex'
  | 'in_range';

export interface ConditionNodeData {
  kind: 'condition';
  label?: string;
  variable: ConditionVariable;
  customVariable?: string;
  operator: ConditionOperator;
  value: string;
  ignoreCase?: boolean;
}

export interface TransferNodeData {
  kind: 'transfer';
  label?: string;
  department?: string;
  extension?: string;
  attended?: boolean;
  ringSeconds?: number;
}

export interface VoicemailNodeData {
  kind: 'voicemail';
  label?: string;
  mailbox?: string;
  maxSeconds?: number;
  greeting?: Prompt;
}

export interface HangupNodeData {
  kind: 'hangup';
  label?: string;
}

/**
 * EXPERIMENTAL — sends an outbound email through an `email`-type connector when
 * the call reaches this block, then continues. `to`/`subject`/`body` may carry
 * ${var} placeholders (caller_id, destination_number, last_digit, digits).
 */
export interface EmailNodeData {
  kind: 'email';
  label?: string;
  /** Id of the email connector to send through (string from the builder). */
  connectorId?: string;
  to?: string;
  subject?: string;
  body?: string;
}

export interface MeetingJoinNodeData {
  kind: 'meeting_join';
  label?: string;
  joinType?: 'internal' | 'external';
  
  // Used if joinType === 'internal'
  prompt?: Prompt;
  apiUrl?: string;
  method?: 'GET' | 'POST';

  // Used if joinType === 'external'
  providerPrompt?: Prompt; // e.g. "Press 1 for Zoom, 2 for Google"
  idPrompt?: Prompt;       // e.g. "Enter your meeting ID"
  providers?: {
    digit: string;         // e.g. "1"
    domain: string;        // e.g. "zoomcrc.com"
  }[];
}

/** Maps a response field (dot path) onto a flow variable. */
export interface VariableAssignment {
  variable: string;
  path: string;
}

/**
 * Calls a `webhook` connector and branches on `success` / `failure`. `body` is a
 * JSON template with ${var} placeholders; blank sends the call facts and vars.
 */
export interface WebhookNodeData {
  kind: 'webhook';
  label?: string;
  connectorId?: string;
  body?: string;
  timeoutMs?: number;
  assign?: VariableAssignment[];
}

/** Collects several digits into `variable`; branches `success` / `invalid`. */
export interface CollectNodeData {
  kind: 'collect';
  label?: string;
  prompt?: Prompt;
  variable?: string;
  minDigits?: number;
  maxDigits?: number;
  terminator?: string;
  timeoutMs?: number;
  interDigitMs?: number;
  tries?: number;
  /** Optional extra validation, e.g. ^\d{10}$ */
  pattern?: string;
  invalidPrompt?: Prompt;
}

/** Sets flow variables; each value is a template that may reference other ${vars}. */
export interface SetVariableNodeData {
  kind: 'set_variable';
  label?: string;
  assignments?: { variable: string; value: string }[];
}

/** Branches open / closed / holiday on the company business-hours schedule. */
export interface BusinessHoursNodeData {
  kind: 'business_hours';
  label?: string;
}

/** Continues the call in another enabled flow (by entry extension); `unavailable` if it can't. */
export interface GotoFlowNodeData {
  kind: 'goto_flow';
  label?: string;
  extension?: string;
}

/** Hands the call to an AI voice agent until hangup; `unavailable` if it can't start. */
export interface AiAgentNodeData {
  kind: 'ai_agent';
  label?: string;
  agentId?: string;
}

/**
 * Lets a phone caller into one of our conference rooms with its room number
 * and PIN; they stay there until hangup. `failed` if they can't get in.
 */
export interface ConferenceJoinNodeData {
  kind: 'conference_join';
  label?: string;
  roomPrompt?: Prompt;
  pinPrompt?: Prompt;
  /** Attempts at the room number + PIN before taking `failed` (default 3). */
  tries?: number;
}

export type IvrNodeData =
  | StartNodeData
  | MenuNodeData
  | PlayNodeData
  | ConditionNodeData
  | TransferNodeData
  | VoicemailNodeData
  | EmailNodeData
  | MeetingJoinNodeData
  | WebhookNodeData
  | CollectNodeData
  | SetVariableNodeData
  | BusinessHoursNodeData
  | GotoFlowNodeData
  | AiAgentNodeData
  | ConferenceJoinNodeData
  | HangupNodeData;

/** A graph node as persisted (React Flow shape — only the fields we need). */
export interface IvrGraphNode {
  id: string;
  type?: string;
  data: IvrNodeData;
}

/** A graph edge as persisted. `sourceHandle` carries the menu-option / branch id. */
export interface IvrGraphEdge {
  id?: string;
  source: string;
  target: string;
  sourceHandle?: string | null;
  targetHandle?: string | null;
}

/** A complete, runnable flow loaded from `ivr_flows`. */
export interface IvrFlowGraph {
  id: string;
  name: string;
  extension: string;
  enabled: boolean;
  nodes: IvrGraphNode[];
  edges: IvrGraphEdge[];
}
