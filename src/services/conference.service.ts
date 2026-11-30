import { EventEmitter } from 'events';
import crypto from 'crypto';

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
}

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
 */
export class ConferenceService extends EventEmitter {
  private rooms = new Map<string, ConferenceRoom>();
  private media: ConferenceMedia | null = null;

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

  /** Create a new room hosted by `hostExt`, returning it. */
  createRoom(hostExt: string, hostName: string, name?: string): ConferenceRoom {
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
      extension: hostExt, name: hostName || hostExt, state: 'invited', muted: false, deaf: false, isHost: true,
    });
    this.rooms.set(room.id, room);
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

  /** Add (or refresh) an invited participant. No-op if the room is gone. */
  addInvite(roomId: string, ext: string, name: string): void {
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
      isHost: existing?.isHost ?? false,
    });
    this.emit('updated', roomId);
  }

  markRinging(roomId: string, ext: string): void {
    const p = this.rooms.get(roomId)?.participants.get(ext);
    if (!p || p.state === 'joined') return;
    p.state = 'ringing';
    this.emit('updated', roomId);
  }

  /** Mark a participant as actively mixed into the room (called from the media path). */
  markJoined(roomId: string, ext: string, name: string, memberId?: string): void {
    const room = this.rooms.get(roomId);
    if (!room) return;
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
    this.emit('updated', roomId);
  }

  /**
   * Remove a participant. If the room has no joined/ringing members left it is
   * destroyed (and 'closed' is emitted). Pending invites alone do not keep a
   * room alive once the joined members have all left.
   */
  markLeft(roomId: string, ext: string): void {
    const room = this.rooms.get(roomId);
    if (!room) return;
    if (!room.participants.delete(ext)) return;

    const stillActive = Array.from(room.participants.values()).some(
      (p) => p.state === 'joined' || p.state === 'ringing',
    );
    if (!stillActive) {
      this.rooms.delete(roomId);
      this.emit('closed', roomId);
      return;
    }
    if (room.hostExtension === ext) this.promoteHost(room);
    this.emit('updated', roomId);
  }

  /** Explicitly destroy a room (e.g. host ends it for everyone). */
  closeRoom(roomId: string): void {
    if (this.rooms.delete(roomId)) this.emit('closed', roomId);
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
