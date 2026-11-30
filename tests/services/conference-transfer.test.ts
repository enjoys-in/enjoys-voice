import { describe, expect, test } from 'bun:test';
import { ConferenceService } from '@/services/conference.service';
import { ConferenceTransfers } from '@/services/conference-transfer';

const alice = { extension: '1001', name: 'Alice' };
const bob = { extension: '1002', name: 'Bob' };
const carol = { extension: '1003', name: 'Carol' };

function setup() {
  const svc = new ConferenceService();
  const commands: string[] = [];
  svc.attachMedia({
    conferenceCommand: async (room, args) => { commands.push(`${room} ${args}`); return true; },
    conferenceRecordingPath: () => '',
  });
  const invited: string[] = [];
  svc.on('invited', (_roomId: string, ext: string) => invited.push(ext));
  const transfers = new ConferenceTransfers(svc);
  const room = transfers.start(alice, bob, carol);
  return { svc, roomId: room.id, invited, commands };
}

describe('ConferenceTransfers (blind)', () => {
  test('invites the caller from the transferer and rings the target with a note', () => {
    const { svc, roomId, invited } = setup();
    expect(invited).toEqual(['1002', '1003']);
    expect(svc.inviteFor(roomId, '1002')!.from).toBe('1001');
    expect(svc.inviteFor(roomId, '1003')!.note).toBe('Alice is transferring Bob to you');
    expect(svc.getRoom(roomId)!.participants.has('1001')).toBe(false);
  });

  test('the target answering completes the transfer', () => {
    const { svc, roomId, invited } = setup();
    svc.markJoined(roomId, '1002', 'Bob', '1');
    svc.markJoined(roomId, '1003', 'Carol', '2');
    svc.markLeft(roomId, '1003');
    expect(invited).toEqual(['1002', '1003']);
  });

  test('if the target declines, the transferer is invited back as host', () => {
    const { svc, roomId, invited } = setup();
    svc.markJoined(roomId, '1002', 'Bob', '1');
    svc.markLeft(roomId, '1003');
    expect(invited).toEqual(['1002', '1003', '1001']);
    expect(svc.inviteFor(roomId, '1001')!.note).toBe('Transfer to Carol failed. Bob is waiting');
    expect(svc.getRoom(roomId)!.hostExtension).toBe('1001');
  });

  test('if the transferer does not come back either, the room is ended', async () => {
    const { svc, roomId, commands } = setup();
    svc.markJoined(roomId, '1002', 'Bob', '1');
    svc.markLeft(roomId, '1003');
    svc.markLeft(roomId, '1001');
    await Promise.resolve();
    expect(commands).toEqual([`conf-${roomId} hup all`]);
    expect(svc.getRoom(roomId)).toBeUndefined();
  });

  test('the caller hanging up while waiting ends the room and withdraws the target invite', async () => {
    const { svc, roomId } = setup();
    svc.markJoined(roomId, '1002', 'Bob', '1');
    svc.markLeft(roomId, '1002');
    await Promise.resolve();
    expect(svc.getRoom(roomId)).toBeUndefined();
  });
});
