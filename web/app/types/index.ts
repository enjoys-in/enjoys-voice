import type { CallDirection, CallRecordStatus, CallStatus } from "./enums";

export * from "./enums";

export interface User {
  extension: string;
  username: string;
  name: string;
  mobile?: string;
  avatar?: string;
  // True when this user is a server-side admin (ADMIN_EXTENSIONS). Drives the
  // admin/user navigation split; populated by the /auth/me refresh.
  isAdmin?: boolean;
}

export interface Contact {
  // Present only for personal address-book entries (backend row id); the global
  // SIP directory entries (presence) have no id.
  id?: number;
  extension: string;
  name: string;
  username: string;
  online: boolean;
  registered: boolean;
  /** External phone number (personal contacts only). */
  phone?: string;
  /** Free-form notes (personal contacts only). */
  notes?: string;
}

export interface CallRecord {
  id: string;
  from: string;
  to: string;
  fromName: string;
  status: CallRecordStatus;
  direction: CallDirection;
  startTime: string;
  endTime?: string;
  duration?: number;
  /** Billed amount for the call in `currency` (0 / absent when unrated). */
  cost?: number;
  /** ISO-4217 currency the cost is denominated in. */
  currency?: string;
}

export interface ActiveCall {
  callId: string;
  peerExtension: string;
  peerName: string;
  direction: CallDirection;
  status: CallStatus;
  startTime: number;
  /** Transport backing this call. Defaults to SIP; "bridge" = PSTN→browser media bridge; "conference" = multi-party room. */
  source?: "sip" | "bridge" | "conference";
  /** When source === "conference", the room id this call is joined to. */
  conferenceRoomId?: string;
}

/** A single member of a multi-party conference room (mirrors the server roster). */
export interface ConferenceParticipant {
  extension: string;
  name: string;
  state: "invited" | "ringing" | "joined" | "left";
  muted: boolean;
  deaf: boolean;
  isHost: boolean;
}

/** Live conference room snapshot pushed over the signaling socket. */
export interface ConferenceRoom {
  roomId: string;
  name: string;
  hostExtension: string;
  locked: boolean;
  recording: boolean;
  /** Phone callers join through the IVR with the room id + this PIN. */
  pin: string;
  participants: ConferenceParticipant[];
}

/** Room/member control sent to the server (permissions are enforced there). */
export type ConferenceControl =
  | { action: "mute"; target: string; muted: boolean }
  | { action: "deaf"; target: string; deaf: boolean }
  | { action: "kick"; target: string }
  | { action: "lock"; locked: boolean }
  | { action: "record"; recording: boolean };

/** An incoming invitation to join a conference room. */
export interface ConferenceInvite {
  roomId: string;
  name: string;
  from: string;
  fromName: string;
  /** Replaces "X is inviting you", e.g. for a transferred call. */
  note?: string;
}

/** Agent availability within a call queue (mirrors the server ACD states). */
export type QueueAgentState = "offline" | "available" | "ringing" | "busy" | "paused" | "wrapup";

/** State of a caller waiting in (or connected through) a queue. */
/** "callback": hung up, keeps their place and waits to be called back; "calling": that callback is being placed. */
export type QueueCallerState = "waiting" | "ringing" | "connected" | "callback" | "calling";

/** Distribution policy used to pick the next agent for a waiting caller. */
export type QueueStrategy = "longest-idle" | "round-robin" | "sequential" | "ring-all";

/** A queue agent as shown on the supervisor dashboard. */
export interface QueueAgentSnapshot {
  extension: string;
  name: string;
  state: QueueAgentState;
  paused: boolean;
  callsHandled: number;
}

/** A caller waiting in (or connected through) a queue. */
export interface QueueCallerSnapshot {
  id: string;
  from: string;
  fromName: string;
  state: QueueCallerState;
  agent?: string;
  /** Seconds the caller has been waiting (at snapshot time). */
  waitingSecs: number;
  /** 0-9, higher is served first. */
  priority?: number;
  /** 1-based place among waiting/callback callers; 0 once connected. */
  position?: number;
}

/** Live snapshot of one call queue pushed over the signaling socket. */
export interface QueueSnapshot {
  id: string;
  name: string;
  strategy: QueueStrategy;
  agents: QueueAgentSnapshot[];
  callers: QueueCallerSnapshot[];
  stats: {
    waiting: number;
    connected: number;
    agentsAvailable: number;
    agentsTotal: number;
    longestWaitSecs: number;
    /** Pending callbacks. */
    callbacks?: number;
  };
}

export interface ForwardingRules {
  busy?: string;
  noAnswer?: string;
  unavailable?: string;
}

export interface UserSettings {
  displayName?: string;
  callerTune: string;
  ringtone: string;
  soundsEnabled: boolean;
  dtmfEnabled: boolean;
  pstnEnabled: boolean;
  pstnMobile?: string;
  pstnCountryCode?: string;
  pstnForwardToBrowser: boolean;
  pstnForwardTarget?: string;
  /** The phone number forwarded to the browser; empty means the account mobile. */
  pstnForwardNumber?: string;
  recordingEnabled: boolean;
  voicemailEnabled: boolean;
  dnd: boolean;
  /** Missed-call / voicemail notification preferences. */
  notifyMissedPush: boolean;
  notifyMissedEmail: boolean;
  notifyVoicemailPush: boolean;
  notifyVoicemailEmail: boolean;
  notificationEmail: string;
  forwarding: ForwardingRules;
  blockedNumbers: string[];
}

export interface SipConfig {
  wsUrl: string;
  sipWsUrl: string;
  domain: string;
  password?: string;
}
