import { EventEmitter } from 'events';
import crypto from 'crypto';
import { FailureLimiter, type FailureStore } from '@/core/failure-limiter';
import { createRedisConnection, type RedisConnection } from './redis';
import { RoomStore, ROOM_EVENTS_CHANNEL, type LeaveResult, type RoomEvent, type StoredMember, type StoredRoom } from './rooms';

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
 * Multi-party conference rooms.
 *
 * A room is bookkeeping around a FreeSWITCH `mod_conference` room named
 * `conf-<id>`: the media mixing happens in FreeSWITCH, this tracks who is
 * invited / joined so the UI can render a live roster and the SIP path can
 * decide who may join. Room state lives in Valkey (RoomStore), shared with the
 * Go call engine, and every change is announced on a pub/sub channel that each
 * instance re-emits locally, so all servers see the same rooms and events.
 *
 * Emits (on every instance):
 *  - 'updated' (roomId): the roster changed — re-broadcast to participants.
 *  - 'closed'  (roomId): the room emptied and was destroyed.
 *  - 'invited' (roomId, ext): someone was invited — deliver the prompt to them.
 *  - 'invite_ended' (roomId, ext): an unanswered invite expired or was cancelled.
 *  - 'member_joined' (roomId, ext) / 'member_left' (roomId, ext): membership
 *    changes, emitted before the room is closed or re-hosted.
 */
export class ConferenceService extends EventEmitter {
  private media: ConferenceMedia | null = null;
  private inviteTimers = new Map<string, ReturnType<typeof setTimeout>>();
  private readonly inviteTtlMs: number;
  /** Wrong room/PIN entries per caller number, so phone callers can't keep guessing. */
  private readonly pinGuard: FailureLimiter;
  private events: RedisConnection | null = null;

  constructor(opts: {
    inviteTtlMs?: number;
    pinMaxFailures?: number;
    pinLockoutMs?: number;
    /** Where PIN failure counts live; in-memory unless given (e.g. Redis, shared by all servers). */
    pinStore?: FailureStore;
    store?: RoomStore;
  } = {}) {
    super();
    this.inviteTtlMs = opts.inviteTtlMs ?? INVITE_TTL_MS;
    const lockoutMs = opts.pinLockoutMs ?? PIN_LOCKOUT_MS;
    this.pinGuard = new FailureLimiter(
      { maxFailures: opts.pinMaxFailures ?? PIN_MAX_FAILURES, windowMs: lockoutMs, lockoutMs },
      opts.pinStore,
    );
    this.store = opts.store ?? new RoomStore();
  }

  private readonly store: RoomStore;

  /** Subscribe to room events raised by any engine instance. */
  async start(): Promise<void> {
    const conn = await createRedisConnection('conference-events');
    await conn.subscribe(ROOM_EVENTS_CHANNEL, (raw) => {
      let ev: RoomEvent;
      try {
        ev = JSON.parse(raw);
      } catch {
        return;
      }
      if (!ev?.roomId || !ev.type) return;
      if (ev.ext !== undefined) this.emit(ev.type, ev.roomId, ev.ext);
      else this.emit(ev.type, ev.roomId);
    });
    this.events = conn;
  }

  async stop(): Promise<void> {
    const conn = this.events;
    this.events = null;
    for (const t of this.inviteTimers.values()) clearTimeout(t);
    this.inviteTimers.clear();
    try {
      await conn?.quit();
    } catch {
      /* already closed */
    }
  }

  /** Attach the media server that applies member/room controls. */
  attachMedia(media: ConferenceMedia): void {
    this.media = media;
  }

  /**
   * Create a new room hosted by `hostExt`, returning it. Pass `invitedBy` when
   * someone else is pulling the host in (they get an invite instead of dialing).
   * Room ids are 6 digits, dialable from a phone keypad.
   */
  async createRoom(hostExt: string, hostName: string, name?: string, invitedBy?: Inviter): Promise<ConferenceRoom> {
    const host: StoredMember = {
      extension: hostExt, name: hostName || hostExt, state: 'invited', muted: false, deaf: false, isHost: true, invitedBy,
    };
    const createdAt = Date.now();
    const pin = String(crypto.randomInt(0, 1_000_000)).padStart(PIN_LENGTH, '0');
    const roomName = (name || '').trim() || 'Conference';
    let id = '';
    do {
      id = String(crypto.randomInt(100_000, 1_000_000));
    } while (!(await this.store.create({ id, name: roomName, host: hostExt, createdAt, pin }, host)));

    this.armInviteTimer(id, hostExt);
    if (invitedBy) this.announce('invited', id, hostExt);
    this.announce('updated', id);
    return {
      id, name: roomName, hostExtension: hostExt, createdAt, locked: false, pin,
      participants: new Map([[hostExt, toParticipant(host)]]),
    };
  }

  async getRoom(roomId: string): Promise<ConferenceRoom | undefined> {
    if (!roomId) return undefined;
    const stored = await this.store.get(roomId);
    return stored && toRoom(stored);
  }

  /**
   * Whether `ext` may enter a room now: only the host and invited members, and
   * not once the room is locked or full (members already in may reconnect).
   */
  async admit(roomId: string, ext: string, maxMembers: number): Promise<AdmitResult> {
    const room = await this.getRoom(roomId);
    if (!room) return 'not_found';
    const member = room.participants.get(ext);
    if (!member) return 'not_invited';
    if (member.state === 'joined') return 'ok';
    if (room.locked) return 'locked';
    if (maxMembers >= 0 && joinedCount(room) >= maxMembers) return 'full';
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
    const room = await this.getRoom(req.roomId);
    if (!room || !pinMatches(room.pin, req.pin)) {
      if (!(await this.pinGuard.fail(caller))) return 'invalid';
      console.warn(`🚫 Conference PIN: ${caller} locked out after repeated wrong entries`);
      return 'blocked';
    }
    await this.pinGuard.succeed(caller);
    if (room.locked) return 'locked';
    if (req.maxMembers >= 0 && joinedCount(room) >= req.maxMembers) return 'full';
    return 'ok';
  }

  /** True while a caller number is locked out of PIN entry. */
  guestBlocked(caller: string): Promise<boolean> {
    return this.pinGuard.isLocked(guestKey(caller));
  }

  /** Add an admitted phone caller as connecting; markJoined/markLeft take it from there. */
  async addGuest(roomId: string, key: string, name: string): Promise<void> {
    if (await this.store.guest(roomId, key, name)) this.announce('updated', roomId);
  }

  async list(): Promise<ConferenceRoom[]> {
    const rooms = await Promise.all((await this.store.ids()).map((id) => this.getRoom(id)));
    return rooms.filter((r): r is ConferenceRoom => !!r);
  }

  /** The room a given extension is currently invited to or joined in, if any. */
  async getRoomForExtension(ext: string): Promise<ConferenceRoom | undefined> {
    return (await this.list()).find((room) => room.participants.has(ext));
  }

  /** Add (or refresh) an invited participant and emit 'invited'. No-op if the room is gone. */
  async addInvite(roomId: string, ext: string, name: string, invitedBy: Inviter, opts: { note?: string; asHost?: boolean } = {}): Promise<void> {
    if (!(await this.store.invite(roomId, ext, name || ext, invitedBy, opts.note ?? '', !!opts.asHost))) return;
    this.armInviteTimer(roomId, ext);
    this.announce('updated', roomId);
    this.announce('invited', roomId, ext);
  }

  /** The invitation waiting for `ext` in a room, if any. */
  async inviteFor(roomId: string, ext: string): Promise<PendingInvite | undefined> {
    const room = await this.getRoom(roomId);
    return room && inviteIn(room, ext);
  }

  /** Invitations still waiting for `ext` to answer (re-sent when they reconnect). */
  async pendingInvites(ext: string): Promise<PendingInvite[]> {
    const out: PendingInvite[] = [];
    for (const room of await this.list()) {
      const invite = inviteIn(room, ext);
      if (invite) out.push(invite);
    }
    return out;
  }

  async markRinging(roomId: string, ext: string): Promise<void> {
    this.clearInviteTimer(roomId, ext);
    if (await this.store.ringing(roomId, ext)) this.announce('updated', roomId);
  }

  /** Mark a participant as actively mixed into the room (called from the media path). */
  async markJoined(roomId: string, ext: string, name: string, memberId?: string): Promise<void> {
    this.clearInviteTimer(roomId, ext);
    if (!(await this.store.joined(roomId, ext, name, memberId ?? ''))) return;
    this.announce('member_joined', roomId, ext);
    this.announce('updated', roomId);
  }

  /**
   * Remove a participant. The room is destroyed (and 'closed' emitted) once no
   * one is joined or dialing in and the host isn't still on the way; pending
   * invites alone don't keep it alive.
   */
  async markLeft(roomId: string, ext: string): Promise<void> {
    this.clearInviteTimer(roomId, ext);
    this.afterLeave(roomId, ext, await this.store.left(roomId, ext));
  }

  /** Hang up everyone still in the room on the media server, then close it. */
  async endRoom(roomId: string): Promise<void> {
    if (!(await this.getRoom(roomId))) return;
    await this.media?.conferenceCommand(conferenceRoomName(roomId), 'hup all');
    await this.closeRoom(roomId);
  }

  /** Explicitly destroy a room (e.g. host ends it for everyone). */
  async closeRoom(roomId: string): Promise<void> {
    const room = await this.getRoom(roomId);
    if (!room) return;
    for (const ext of room.participants.keys()) this.clearInviteTimer(roomId, ext);
    await this.store.remove(roomId);
    this.announce('closed', roomId);
  }

  /** Whether a new member may enter right now (the room isn't locked). */
  async isLocked(roomId: string): Promise<boolean> {
    return (await this.getRoom(roomId))?.locked ?? false;
  }

  /**
   * Apply a room/member control on behalf of `actor`. Any member may mute or
   * unmute themselves; the host may also mute (never unmute) others, and alone
   * may deafen, remove, lock and record. Returns an error message, or null.
   */
  async control(roomId: string, actor: string, c: ConferenceControl): Promise<string | null> {
    const room = await this.getRoom(roomId);
    if (!room || !room.participants.has(actor)) return 'Not a member of this room';
    if (!this.media) return 'Conference controls are unavailable';
    const isHost = room.hostExtension === actor;
    const name = conferenceRoomName(room.id);

    switch (c.action) {
      case 'mute': {
        if (c.target !== actor && !(isHost && c.muted)) return 'Only the host can mute others, and only members can unmute themselves';
        const member = joinedMember(room, c.target);
        if (!member) return 'That member is not in the room';
        if (!(await this.media.conferenceCommand(name, `${c.muted ? 'mute' : 'unmute'} ${member.memberId}`))) return 'Mute failed';
        await this.store.setMemberFlag(room.id, c.target, 'muted', c.muted);
        break;
      }
      case 'deaf': {
        if (!isHost) return 'Only the host can do that';
        const member = joinedMember(room, c.target);
        if (!member) return 'That member is not in the room';
        if (!(await this.media.conferenceCommand(name, `${c.deaf ? 'deaf' : 'undeaf'} ${member.memberId}`))) return 'Deafen failed';
        await this.store.setMemberFlag(room.id, c.target, 'deaf', c.deaf);
        break;
      }
      case 'kick': {
        if (!isHost || c.target === actor) return 'Only the host can remove others';
        const target = room.participants.get(c.target);
        if (target?.state === 'invited') {
          await this.endInvite(room.id, c.target);
          return null;
        }
        if (target?.state === 'ringing') return 'They are connecting, try again in a moment';
        const member = joinedMember(room, c.target);
        if (!member) return 'That member is not in the room';
        if (!(await this.media.conferenceCommand(name, `hup ${member.memberId}`))) return 'Remove failed';
        return null;
      }
      case 'lock': {
        if (!isHost) return 'Only the host can do that';
        if (!(await this.media.conferenceCommand(name, c.locked ? 'lock' : 'unlock'))) return 'Lock failed';
        await this.store.setRoom(room.id, 'locked', c.locked ? '1' : '0');
        break;
      }
      case 'record': {
        if (!isHost) return 'Only the host can do that';
        if (c.recording === !!room.recordingFile) return null;
        const file = c.recording ? this.media.conferenceRecordingPath(room.id) : room.recordingFile!;
        if (!(await this.media.conferenceCommand(name, `recording ${c.recording ? 'start' : 'stop'} ${file}`))) return 'Recording failed';
        await this.store.setRoom(room.id, 'recording', c.recording ? file : '');
        break;
      }
    }
    this.announce('updated', roomId);
    return null;
  }

  /** Public, serializable view of a room for pushing to clients. */
  async snapshot(roomId: string): Promise<ConferenceSnapshot | undefined> {
    const room = await this.getRoom(roomId);
    return room && snapshotOf(room);
  }

  /** Withdraw an unanswered invitation; tells the invitee via 'invite_ended'. */
  private async endInvite(roomId: string, ext: string): Promise<void> {
    this.clearInviteTimer(roomId, ext);
    const result = await this.store.left(roomId, ext, true);
    if (result === 'none') return;
    this.afterLeave(roomId, ext, result);
    this.announce('invite_ended', roomId, ext);
  }

  private afterLeave(roomId: string, ext: string, result: LeaveResult): void {
    if (result === 'none') return;
    this.announce('member_left', roomId, ext);
    this.announce(result === 'closed' ? 'closed' : 'updated', roomId);
  }

  private armInviteTimer(roomId: string, ext: string): void {
    this.clearInviteTimer(roomId, ext);
    const timer = setTimeout(() => {
      this.inviteTimers.delete(`${roomId}:${ext}`);
      this.endInvite(roomId, ext).catch((err: any) =>
        console.warn(`⚠️  conference ${roomId}: invite expiry failed (${err?.message})`),
      );
    }, this.inviteTtlMs);
    timer.unref?.();
    this.inviteTimers.set(`${roomId}:${ext}`, timer);
  }

  private clearInviteTimer(roomId: string, ext: string): void {
    const key = `${roomId}:${ext}`;
    clearTimeout(this.inviteTimers.get(key));
    this.inviteTimers.delete(key);
  }

  /** Publish a room event; every instance (this one included) re-emits it. */
  private announce(type: RoomEvent['type'], roomId: string, ext?: string): void {
    this.store.publish(ext === undefined ? { type, roomId } : { type, roomId, ext }).catch((err: any) =>
      console.warn(`⚠️  conference ${roomId}: ${type} not published (${err?.message})`),
    );
  }
}

function toParticipant(m: StoredMember): ConferenceParticipant {
  return {
    extension: m.extension,
    name: m.name,
    state: m.state,
    joinedAt: m.joinedAt,
    muted: !!m.muted,
    deaf: !!m.deaf,
    isHost: !!m.isHost,
    memberId: m.memberId,
    invitedBy: m.invitedBy ?? undefined,
    note: m.note,
  };
}

function toRoom(s: StoredRoom): ConferenceRoom {
  return {
    id: s.id,
    name: s.name,
    hostExtension: s.host,
    createdAt: s.createdAt,
    locked: s.locked,
    recordingFile: s.recording || undefined,
    pin: s.pin,
    participants: new Map(s.members.map((m) => [m.extension, toParticipant(m)])),
  };
}

function joinedCount(room: ConferenceRoom): number {
  let n = 0;
  for (const p of room.participants.values()) if (p.state === 'joined') n++;
  return n;
}

function joinedMember(room: ConferenceRoom, ext: string): ConferenceParticipant | undefined {
  const p = room.participants.get(ext);
  return p?.state === 'joined' && p.memberId && /^\d+$/.test(p.memberId) ? p : undefined;
}

function inviteIn(room: ConferenceRoom, ext: string): PendingInvite | undefined {
  const p = room.participants.get(ext);
  if (p?.state !== 'invited' || !p.invitedBy) return undefined;
  return { roomId: room.id, name: room.name, from: p.invitedBy.extension, fromName: p.invitedBy.name, note: p.note };
}

function snapshotOf(room: ConferenceRoom): ConferenceSnapshot {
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
