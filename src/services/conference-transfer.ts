import type { ConferenceRoom, ConferenceService, Inviter } from './conference.service';

interface Transfer {
  from: Inviter;
  peer: Inviter;
  target: Inviter;
  /** ringing: waiting for the target; returning: the target didn't answer, calling the transferer back. */
  stage: 'ringing' | 'returning';
}

/**
 * Blind transfers built on conference rooms. The transferred party (`peer`) is
 * moved into a new room and hears hold music while the target's invite rings.
 * If the target declines or doesn't answer, the transferer is invited back so
 * the caller isn't stranded; if they don't come back either, the room ends.
 */
export class ConferenceTransfers {
  private transfers = new Map<string, Transfer>();

  constructor(private readonly conference: ConferenceService) {
    conference.on('member_joined', (roomId: string, ext: string) => this.onJoined(roomId, ext));
    conference.on('member_left', (roomId: string, ext: string) => this.onLeft(roomId, ext));
    conference.on('closed', (roomId: string) => this.transfers.delete(roomId));
  }

  async start(from: Inviter, peer: Inviter, target: Inviter): Promise<ConferenceRoom> {
    const room = await this.conference.createRoom(peer.extension, peer.name, `Call from ${from.name}`, from);
    this.transfers.set(room.id, { from, peer, target, stage: 'ringing' });
    await this.conference.addInvite(room.id, target.extension, target.name, from, {
      note: `${from.name} is transferring ${peer.name} to you`,
    });
    return room;
  }

  private onJoined(roomId: string, ext: string): void {
    const t = this.transfers.get(roomId);
    if (!t) return;
    const done = t.stage === 'ringing' ? t.target.extension : t.from.extension;
    if (ext === done) this.transfers.delete(roomId);
  }

  private onLeft(roomId: string, ext: string): void {
    const t = this.transfers.get(roomId);
    if (!t) return;

    if (ext === t.peer.extension) {
      this.transfers.delete(roomId);
      void this.conference.endRoom(roomId);
    } else if (t.stage === 'ringing' && ext === t.target.extension) {
      t.stage = 'returning';
      this.conference.addInvite(roomId, t.from.extension, t.from.name, t.peer, {
        note: `Transfer to ${t.target.name} failed. ${t.peer.name} is waiting`,
        asHost: true,
      }).catch((err: any) => console.warn(`⚠️  transfer ${roomId}: call-back invite failed (${err?.message})`));
    } else if (t.stage === 'returning' && ext === t.from.extension) {
      this.transfers.delete(roomId);
      void this.conference.endRoom(roomId);
    }
  }
}
