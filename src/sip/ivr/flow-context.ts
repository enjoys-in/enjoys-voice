import type { IvrFlowGraph, IvrGraphEdge, Prompt } from './flow.types';
import type { Connectors } from './connectors';
import { SAY_ONCE_PREFIX } from '@/core';
import { edgeFrom, renderPrompt, substituteVars } from './helpers';

export interface FlowRunnerContext {
  callId: string;
  callerNumber: string;
  /** The dialed DID/extension that selected this flow. */
  dialedNumber: string;
}

export interface CollectDigitsOptions {
  maxDigits: number;
  terminator?: string;
  /** Wait for the first key after the prompt finishes. */
  firstDigitMs: number;
  /** Wait between keys once the caller has started typing. */
  interDigitMs: number;
  label?: string;
}

/** Media primitives supplied by the IVR system (FreeSWITCH lives behind these). */
export interface FlowRunnerHandlers {
  /** Play a file, `say:` text or `say-once:` (per-call) text. */
  play(file: string): Promise<void>;
  /** Play a prompt and collect ONE DTMF digit (barge-in); '' on no/invalid input. */
  collect(
    prompt: string,
    opts: { valid?: string; tries?: number; waitMs?: number; label?: string },
  ): Promise<string>;
  /** Play a prompt and collect several digits; '' on no input or hangup. */
  collectDigits(prompt: string, opts: CollectDigitsOptions): Promise<string>;
  voicemail(mailbox: string, opts: { greeting?: string; maxSeconds?: number }): Promise<void>;
  /** Resolves false when routing gated the transfer and announced instead (terminal). */
  transfer(opts: { department?: string; extension?: string; ringSeconds?: number; isExternalSip?: boolean }): Promise<boolean>;
  /** Hand the call to an AI agent until hangup; false if the AI runtime is unavailable. */
  aiAgent?(agentId: string): Promise<boolean>;
  /** Put the caller in a conference room until they leave; false if they couldn't be joined. */
  joinConference?(roomId: string): Promise<boolean>;
  isHungUp(): boolean;
}

/** Why a phone caller may or may not enter a conference room; `blocked` = too many wrong entries. */
export type GuestAdmission = 'ok' | 'invalid' | 'locked' | 'full' | 'blocked';

/** Our conference rooms, as seen by the current phone caller. */
export interface ConferenceRooms {
  /** Check a room number + PIN; an unknown room and a wrong PIN both read as `invalid`. */
  admitGuest(roomId: string, pin: string): Promise<GuestAdmission>;
  /** True while this caller is locked out after too many wrong entries. */
  callerBlocked(): Promise<boolean>;
}

export type BusinessHoursStatus = 'open' | 'closed' | 'holiday';

/** Company schedule (implemented by the routing module's orchestrator). */
export interface BusinessSchedule {
  businessHoursStatus(now?: Date): Promise<BusinessHoursStatus>;
}

/** Looks up another enabled flow by its entry extension (Go to flow). */
export interface FlowLoader {
  load(extension: string): Promise<IvrFlowGraph | undefined>;
}

/** Non-media integrations available to nodes. */
export interface FlowServices {
  connectors: Connectors;
  flows?: FlowLoader;
  /** Absent when routing isn't configured; schedule-aware nodes then treat the company as open. */
  schedule?: BusinessSchedule;
  conferences?: ConferenceRooms;
}

export type FlowResult =
  | 'completed'
  | 'voicemail'
  | 'transferred'
  | 'announced'
  | 'hangup'
  | 'error';

const VAR_NAME = /^[A-Za-z_]\w{0,63}$/;
const RESERVED_VARS = new Set(['caller_id', 'caller_number', 'dialed_number', 'destination_number']);

/** Per-call state shared by every node: call facts, variables and graph lookups. */
export class FlowContext {
  readonly vars: Record<string, string>;

  constructor(
    private current: IvrFlowGraph,
    readonly call: FlowRunnerContext,
    readonly media: FlowRunnerHandlers,
    readonly services: FlowServices,
  ) {
    this.vars = {
      caller_id: call.callerNumber,
      caller_number: call.callerNumber,
      dialed_number: call.dialedNumber,
      destination_number: call.dialedNumber,
      last_digit: '',
      digits: '',
    };
  }

  get flow(): IvrFlowGraph {
    return this.current;
  }

  /** Continue in another flow; variables carry over. */
  enterFlow(flow: IvrFlowGraph): void {
    this.current = flow;
  }

  /** Record caller input: `last_digit` is its final key, `digits` accumulates. */
  recordInput(input: string): void {
    this.vars.last_digit = input.slice(-1);
    this.vars.digits += input;
  }

  /** Set a flow variable; call identity vars and invalid names are refused. */
  setVar(name: string, value: string): boolean {
    if (!VAR_NAME.test(name) || RESERVED_VARS.has(name)) return false;
    this.vars[name] = value;
    return true;
  }

  /** Target of the first edge leaving `nodeId` (optionally through `handle`). */
  next(nodeId: string, handle?: string): string | undefined {
    return edgeFrom(this.flow.edges, nodeId, handle)?.target;
  }

  outEdges(nodeId: string): IvrGraphEdge[] {
    return this.flow.edges.filter((e) => e.source === nodeId);
  }

  render(template: string): string {
    return substituteVars(template, this.vars);
  }

  /** Like render, but values are JSON-string-escaped for use inside a JSON template. */
  renderJson(template: string): string {
    const escaped = Object.fromEntries(
      Object.entries(this.vars).map(([k, v]) => [k, JSON.stringify(v).slice(1, -1)]),
    );
    return substituteVars(template, escaped);
  }

  /**
   * Render a prompt; ${var} in TTS text is filled in (unknown vars become empty)
   * and marked `say-once:` so per-call values aren't cached long-term.
   */
  prompt(prompt?: Prompt): string | null {
    if (prompt?.mode === 'tts' && prompt.text?.includes('${')) {
      const rendered = renderPrompt({ ...prompt, text: substituteVars(prompt.text, this.vars, '') });
      return rendered && SAY_ONCE_PREFIX + rendered.slice('say:'.length);
    }
    return renderPrompt(prompt);
  }
}
