import { EventEmitter } from 'events';
import crypto from 'crypto';
import { FailureLimiter, type FailureStore } from '@/core/failure-limiter';

/**
 * State of a single participant within a conference room.
 *  - invited:  the host asked them to join; their browser was notified but they
 *              have not dialed in yet (or are still ringing).
 *  - ringing:  their browser is placing the SIP call into the room.
 *  - joined:   their leg is anchored on the media server and mixed into the room.
 *  - left:     they hung up / declined (transient, then pruned).
 */
export type ConferenceParticipantState = 'invited' | 'ringing' | 'joined' | 'left';

export interface ConferenceParticipant {
  extension: string;
  name: string;
  state: ConferenceParticipantState;
  /** Epoch ms the participant's leg actually joined the room. */
  joinedAt?: number;
  muted: boolean;
  /** Can't hear the room. */
  deaf: boolean;
  /** True for the participant that created the room. */
  isHost: boolean;
  /** FreeSWITCH conference member id, set once the leg is mixed in. */
  memberId?: string;
  /** Who sent the pending invitation. */
  invitedBy?: Inviter;
  /** Line shown on the invitee's prompt instead of "X is inviting you". */
  note?: string;
}

export interface Inviter {
  extension: string;
  name: string;
}

/** An unanswered invitation, as sent to the invitee. */
export interface PendingInvite {
  roomId: string;
  name: string;
  from: string;
  fromName: string;
  note?: string;
}

/** How long an invitation rings before it's withdrawn. */
export const INVITE_TTL_MS = 60_000;

export interface ConferenceRoom {
  id: string;
  /** Human label shown in the UI (defaults to "Conference"). */
  name: string;
  hostExtension: string;
  createdAt: number;
  participants: Map<string, ConferenceParticipant>;
  /** No new members may join while locked. */
  locked: boolean;
  /** FreeSWITCH path of the active room recording, if any. */
  recordingFile?: string;
  /** Numeric PIN phone callers enter with the room id. */
  pin: string;
}

export const PIN_LENGTH = 6;

export type AdmitResult = 'ok' | 'not_found' | 'not_invited' | 'locked' | 'full';

/** Phone-caller admission; `blocked` = too many wrong entries from that number. */
export type GuestAdmission = 'ok' | 'invalid' | 'locked' | 'full' | 'blocked';

export const PIN_MAX_FAILURES = 5;
export const PIN_LOCKOUT_MS = 15 * 60_000;

/** Serializable participant shape pushed to clients over WebSocket. */
export interface ConferenceRosterEntry {
  extension: string;
  name: string;
  state: ConferenceParticipantState;
  muted: boolean;
  deaf: boolean;
  isHost: boolean;
}

/** Serializable room snapshot pushed to clients over WebSocket. */
export interface ConferenceSnapshot {
  roomId: string;
  name: string;
  hostExtension: string;
  locked: boolean;
  recording: boolean;
  /** Only ever sent to the room's own members. */
  pin: string;
  participants: ConferenceRosterEntry[];
}

/** Runs `conference <room> <args>` on the media server; resolves false on failure. */
export interface ConferenceMedia {
  conferenceCommand(roomName: string, args: string): Promise<boolean>;
  /** FreeSWITCH path to record a room to. */
  conferenceRecordingPath(roomId: string): string;
}

export type ConferenceControl =
  | { action: 'mute'; target: string; muted: boolean }
  | { action: 'deaf'; target: string; deaf: boolean }
  | { action: 'kick'; target: string }
  | { action: 'lock'; locked: boolean }
  | { action: 'record'; recording: boolean };

/** Validate an untrusted control message (e.g. from the signaling socket). */
export function parseConferenceControl(msg: any): ConferenceControl | null {
  const target = String(msg?.target ?? '').trim();
  const flag = (v: unknown) => (typeof v === 'boolean' ? v : null);
  switch (msg?.action) {
    case 'mute': return target && flag(msg.muted) !== null ? { action: 'mute', target, muted: msg.muted } : null;
    case 'deaf': return target && flag(msg.deaf) !== null ? { action: 'deaf', target, deaf: msg.deaf } : null;
    case 'kick': return target ? { action: 'kick', target } : null;
    case 'lock': return flag(msg.locked) !== null ? { action: 'lock', locked: msg.locked } : null;
    case 'record': return flag(msg.recording) !== null ? { action: 'record', recording: msg.recording } : null;
    default: return null;
  }
}

/** Withheld caller IDs share one bucket, so hiding the number doesn't reset the count. */
const guestKey = (caller: string) => caller.trim() || 'unknown';

function pinMatches(expected: string, given: string): boolean {
  const a = Buffer.from(expected);
  const b = Buffer.from(given);
  return a.length === b.length && crypto.timingSafeEqual(a, b);
}

/** FreeSWITCH conference name for a room id. */
export const conferenceRoomName = (roomId: string) => `conf-${roomId}`;

/**
 * In-memory registry of active multi-party conference rooms.
 *
 * A room is just bookkeeping around a FreeSWITCH `mod_conference` room named
 * `conf-<id>`: the media mixing happens in FreeSWITCH, this tracks who is
 * invited / joined so the UI can render a live roster and the SIP path can
 * decide who may join. It is shared (single instance) between the SIP
 * server (writes join/leave from the media path) and the signaling server
 * (reads the roster, sends invites, broadcasts updates).
 *
 * Emits:
 *  - 'updated' (roomId): the roster changed — re-broadcast to participants.
 *  - 'closed'  (roomId): the room emptied and was destroyed.
 *  - 'invited' (roomId, ext): someone was invited — deliver the prompt to them.
 *  - 'invite_ended' (roomId, ext): an unanswered invite expired or was cancelled.
 *  - 'member_joined' (roomId, ext) / 'member_left' (roomId, ext): membership
 *    changes, emitted before the room is closed or re-hosted.
 */
export class ConferenceService extends EventEmitter {
  private rooms = new Map<string, ConferenceRoom>();
  private media: ConferenceMedia | null = null;
  private inviteTimers = new Map<string, ReturnType<typeof setTimeout>>();
  private readonly inviteTtlMs: number;
  /** Wrong room/PIN entries per caller number, so phone callers can't keep guessing. */
  private readonly pinGuard: FailureLimiter;

  constructor(opts: {
    inviteTtlMs?: number;
    pinMaxFailures?: number;
    pinLockoutMs?: number;
    /** Where PIN failure counts live; in-memory unless given (e.g. Redis, shared by all servers). */
    pinStore?: FailureStore;
  } = {}) {
    super();
    this.inviteTtlMs = opts.inviteTtlMs ?? INVITE_TTL_MS;
    const lockoutMs = opts.pinLockoutMs ?? PIN_LOCKOUT_MS;
    this.pinGuard = new FailureLimiter(
      { maxFailures: opts.pinMaxFailures ?? PIN_MAX_FAILURES, windowMs: lockoutMs, lockoutMs },
      opts.pinStore,
    );
  }

  /** Attach the media server that applies member/room controls. */
  attachMedia(media: ConferenceMedia): void {
    this.media = media;
  }

  /** A 6-digit room id, dialable from a phone keypad. */
  private generateId(): string {
    let id = '';
    do {
      id = String(crypto.randomInt(100_000, 1_000_000));
    } while (this.rooms.has(id));
    return id;
  }

  /**
   * Create a new room hosted by `hostExt`, returning it. Pass `invitedBy` when
   * someone else is pulling the host in (they get an invite instead of dialing).
   */
  createRoom(hostExt: string, hostName: string, name?: string, invitedBy?: Inviter): ConferenceRoom {
    const room: ConferenceRoom = {
      id: this.generateId(),
      name: (name || '').trim() || 'Conference',
      hostExtension: hostExt,
      createdAt: Date.now(),
      participants: new Map(),
      locked: false,
      pin: String(crypto.randomInt(0, 1_000_000)).padStart(PIN_LENGTH, '0'),
    };
    room.participants.set(hostExt, {
      extension: hostExt, name: hostName || hostExt, state: 'invited', muted: false, deaf: false, isHost: true, invitedBy,
    });
    this.rooms.set(room.id, room);
    this.armInviteTimer(room.id, hostExt);
    if (invitedBy) this.emit('invited', room.id, hostExt);
    this.emit('updated', room.id);
    return room;
  }

  getRoom(roomId: string): ConferenceRoom | undefined {
    return this.rooms.get(roomId);
  }

  /**
   * Whether `ext` may enter a room now: only the host and invited members, and
   * not once the room is locked or full (members already in may reconnect).
   */
  admit(roomId: string, ext: string, maxMembers: number): AdmitResult {
    const room = this.rooms.get(roomId);
    if (!room) return 'not_found';
    const member = room.participants.get(ext);
    if (!member) return 'not_invited';
    if (member.state === 'joined') return 'ok';
    if (room.locked) return 'locked';
    if (maxMembers >= 0 && this.joinedCount(room) >= maxMembers) return 'full';
    return 'ok';
  }

  /**
   * Whether a phone caller with this room id + PIN may enter. An unknown room
   * reads as a wrong PIN, and too many wrong entries lock the caller's number
   * out (`blocked`) for a while, whatever room they try.
   */
  async admitGuest(req: { roomId: string; pin: string; caller: string; maxMembers: number }): Promise<GuestAdmission> {
    const caller = guestKey(req.caller);
    if (await this.pinGuard.isLocked(caller)) return 'blocked';
    const room = this.rooms.get(req.roomId);
    if (!room || !pinMatches(room.pin, req.pin)) {
      if (!(await this.pinGuard.fail(caller))) return 'invalid';
      console.warn(`🚫 Conference PIN: ${caller} locked out after repeated wrong entries`);
      return 'blocked';
    }
    await this.pinGuard.succeed(caller);
    if (room.locked) return 'locked';
    if (req.maxMembers >= 0 && this.joinedCount(room) >= req.maxMembers) return 'full';
    return 'ok';
  }

  /** True while a caller number is locked out of PIN entry. */
  guestBlocked(caller: string): Promise<boolean> {
    return this.pinGuard.isLocked(guestKey(caller));
  }

  /** Add an admitted phone caller as connecting; markJoined/markLeft take it from there. */
  addGuest(roomId: string, key: string, name: string): void {
    const room = this.rooms.get(roomId);
    if (!room || room.participants.get(key)?.state === 'joined') return;
    room.participants.set(key, { extension: key, name, state: 'ringing', muted: false, deaf: false, isHost: false });
    this.emit('updated', roomId);
  }

  private joinedCount(room: ConferenceRoom): number {
    let n = 0;
    for (const p of room.participants.values()) if (p.state === 'joined') n++;
    return n;
  }

  /** The room a given extension is currently invited to or joined in, if any. */
  getRoomForExtension(ext: string): ConferenceRoom | undefined {
    for (const room of this.rooms.values()) {
      if (room.participants.has(ext)) return room;
    }
    return undefined;
  }

  list(): ConferenceRoom[] {
    return Array.from(this.rooms.values());
  }

  /** Add (or refresh) an invited participant and emit 'invited'. No-op if the room is gone. */
  addInvite(roomId: string, ext: string, name: string, invitedBy: Inviter, opts: { note?: string; asHost?: boolean } = {}): void {
    const room = this.rooms.get(roomId);
    if (!room) return;
    const existing = room.participants.get(ext);
    if (existing && existing.state === 'joined') return; // already in
    room.participants.set(ext, {
      extension: ext,
      name: name || ext,
      state: 'invited',
      muted: existing?.muted ?? false,
      deaf: existing?.deaf ?? false,
      isHost: opts.asHost ?? existing?.isHost ?? false,
      invitedBy,
      note: opts.note,
    });
    if (opts.asHost) {
      for (const p of room.participants.values()) p.isHost = p.extension === ext;
      room.hostExtension = ext;
    }
    this.armInviteTimer(roomId, ext);
    this.emit('updated', roomId);
    this.emit('invited', roomId, ext);
  }

  /** The invitation waiting for `ext` in a room, if any. */
  inviteFor(roomId: string, ext: string): PendingInvite | undefined {
    const room = this.rooms.get(roomId);
    const p = room?.participants.get(ext);
    if (!room || p?.state !== 'invited' || !p.invitedBy) return undefined;
    return { roomId: room.id, name: room.name, from: p.invitedBy.extension, fromName: p.invitedBy.name, note: p.note };
  }

  /** Invitations still waiting for `ext` to answer (re-sent when they reconnect). */
  pendingInvites(ext: string): PendingInvite[] {
    const out: PendingInvite[] = [];
    for (const room of this.rooms.values()) {
      const invite = this.inviteFor(room.id, ext);
      if (invite) out.push(invite);
    }
    return out;
  }

  markRinging(roomId: string, ext: string): void {
    const p = this.rooms.get(roomId)?.participants.get(ext);
    if (!p || p.state === 'joined') return;
    this.clearInviteTimer(roomId, ext);
    p.state = 'ringing';
    this.emit('updated', roomId);
  }

  /** Withdraw an unanswered invitation; tells the invitee via 'invite_ended'. */
  private endInvite(roomId: string, ext: string): void {
    const p = this.rooms.get(roomId)?.participants.get(ext);
    if (p?.state !== 'invited') return;
    this.markLeft(roomId, ext);
    this.emit('invite_ended', roomId, ext);
  }

  private armInviteTimer(roomId: string, ext: string): void {
    this.clearInviteTimer(roomId, ext);
    const timer = setTimeout(() => this.endInvite(roomId, ext), this.inviteTtlMs);
    timer.unref?.();
    this.inviteTimers.set(`${roomId}:${ext}`, timer);
  }

  private clearInviteTimer(roomId: string, ext: string): void {
    const key = `${roomId}:${ext}`;
    clearTimeout(this.inviteTimers.get(key));
    this.inviteTimers.delete(key);
  }

  /** Mark a participant as actively mixed into the room (called from the media path). */
  markJoined(roomId: string, ext: string, name: string, memberId?: string): void {
    const room = this.rooms.get(roomId);
    if (!room) return;
    this.clearInviteTimer(roomId, ext);
    const existing = room.participants.get(ext);
    room.participants.set(ext, {
      extension: ext,
      name: name || existing?.name || ext,
      state: 'joined',
      joinedAt: Date.now(),
      muted: false,
      deaf: false,
      isHost: existing?.isHost ?? room.participants.size === 0,
      memberId,
    });
    this.emit('member_joined', roomId, ext);
    this.emit('updated', roomId);
  }

  /**
   * Remove a participant. The room is destroyed (and 'closed' emitted) once no
   * one is joined or dialing in and the host isn't still on the way; pending
   * invites alone don't keep it alive.
   */
  markLeft(roomId: string, ext: string): void {
    const room = this.rooms.get(roomId);
    if (!room) return;
    this.clearInviteTimer(roomId, ext);
    if (!room.participants.delete(ext)) return;
    this.emit('member_left', roomId, ext);
    if (!this.rooms.has(roomId)) return;

    const stillActive = Array.from(room.participants.values()).some(
      (p) => p.state === 'joined' || p.state === 'ringing' || p.isHost,
    );
    if (!stillActive) {
      this.closeRoom(roomId);
      return;
    }
    if (room.hostExtension === ext) this.promoteHost(room);
    this.emit('updated', roomId);
  }

  /** Hang up everyone still in the room on the media server, then close it. */
  async endRoom(roomId: string): Promise<void> {
    if (!this.rooms.has(roomId)) return;
    await this.media?.conferenceCommand(conferenceRoomName(roomId), 'hup all');
    this.closeRoom(roomId);
  }

  /** Explicitly destroy a room (e.g. host ends it for everyone). */
  closeRoom(roomId: string): void {
    const room = this.rooms.get(roomId);
    if (!room) return;
    for (const ext of room.participants.keys()) this.clearInviteTimer(roomId, ext);
    this.rooms.delete(roomId);
    this.emit('closed', roomId);
  }

  /** Whether a new member may enter right now (the room isn't locked). */
  isLocked(roomId: string): boolean {
    return this.rooms.get(roomId)?.locked ?? false;
  }

  /**
   * Apply a room/member control on behalf of `actor`. Any member may mute or
   * unmute themselves; the host may also mute (never unmute) others, and alone
   * may deafen, remove, lock and record. Returns an error message, or null.
   */
  async control(roomId: string, actor: string, c: ConferenceControl): Promise<string | null> {
    const room = this.rooms.get(roomId);
    if (!room || !room.participants.has(actor)) return 'Not a member of this room';
    if (!this.media) return 'Conference controls are unavailable';
    const isHost = room.hostExtension === actor;
    const name = conferenceRoomName(room.id);

    switch (c.action) {
      case 'mute': {
        if (c.target !== actor && !(isHost && c.muted)) return 'Only the host can mute others, and only members can unmute themselves';
        const member = this.joinedMember(room, c.target);
        if (!member) return 'That member is not in the room';
        if (!(await this.media.conferenceCommand(name, `${c.muted ? 'mute' : 'unmute'} ${member.memberId}`))) return 'Mute failed';
        member.muted = c.muted;
        break;
      }
      case 'deaf': {
        if (!isHost) return 'Only the host can do that';
        const member = this.joinedMember(room, c.target);
        if (!member) return 'That member is not in the room';
        if (!(await this.media.conferenceCommand(name, `${c.deaf ? 'deaf' : 'undeaf'} ${member.memberId}`))) return 'Deafen failed';
        member.deaf = c.deaf;
        break;
      }
      case 'kick': {
        if (!isHost || c.target === actor) return 'Only the host can remove others';
        const target = room.participants.get(c.target);
        if (target?.state === 'invited') {
          this.endInvite(room.id, c.target);
          return null;
        }
        if (target?.state === 'ringing') return 'They are connecting, try again in a moment';
        const member = this.joinedMember(room, c.target);
        if (!member) return 'That member is not in the room';
        if (!(await this.media.conferenceCommand(name, `hup ${member.memberId}`))) return 'Remove failed';
        return null;
      }
      case 'lock': {
        if (!isHost) return 'Only the host can do that';
        if (!(await this.media.conferenceCommand(name, c.locked ? 'lock' : 'unlock'))) return 'Lock failed';
        room.locked = c.locked;
        break;
      }
      case 'record': {
        if (!isHost) return 'Only the host can do that';
        if (c.recording === !!room.recordingFile) return null;
        const file = c.recording ? this.media.conferenceRecordingPath(room.id) : room.recordingFile!;
        if (!(await this.media.conferenceCommand(name, `recording ${c.recording ? 'start' : 'stop'} ${file}`))) return 'Recording failed';
        room.recordingFile = c.recording ? file : undefined;
        break;
      }
    }
    this.emit('updated', roomId);
    return null;
  }

  private joinedMember(room: ConferenceRoom, ext: string): ConferenceParticipant | undefined {
    const p = room.participants.get(ext);
    return p?.state === 'joined' && p.memberId && /^\d+$/.test(p.memberId) ? p : undefined;
  }

  /** Hand the host role to the longest-joined member when the host leaves. */
  private promoteHost(room: ConferenceRoom): void {
    const next = Array.from(room.participants.values())
      .filter((p) => p.state === 'joined')
      .sort((a, b) => (a.joinedAt ?? 0) - (b.joinedAt ?? 0))[0];
    if (!next) return;
    next.isHost = true;
    room.hostExtension = next.extension;
  }

  /** Public, serializable view of a room for pushing to clients. */
  snapshot(roomId: string): ConferenceSnapshot | undefined {
    const room = this.rooms.get(roomId);
    if (!room) return undefined;
    return {
      roomId: room.id,
      name: room.name,
      hostExtension: room.hostExtension,
      locked: room.locked,
      recording: !!room.recordingFile,
      pin: room.pin,
      participants: Array.from(room.participants.values()).map((p) => ({
        extension: p.extension,
        name: p.name,
        state: p.state,
        muted: p.muted,
        deaf: p.deaf,
        isHost: p.isHost,
      })),
    };
  }
}
