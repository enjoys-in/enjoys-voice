import { describe, expect, test } from 'bun:test';
import { ConferenceService, parseConferenceControl } from '@/services/conference.service';

function setup(opts: { fail?: boolean } = {}) {
  const commands: string[] = [];
  const svc = new ConferenceService();
  svc.attachMedia({
    conferenceCommand: async (room, args) => {
      commands.push(`${room} ${args}`);
      return !opts.fail;
    },
    conferenceRecordingPath: (id) => `/rec/conference/${id}/1.wav`,
  });
  const room = svc.createRoom('1001', 'Alice');
  svc.addInvite(room.id, '1002', 'Bob');
  svc.addInvite(room.id, '1003', 'Carol');
  svc.markJoined(room.id, '1001', 'Alice', '1');
  svc.markJoined(room.id, '1002', 'Bob', '2');
  return { svc, roomId: room.id, name: `conf-${room.id}`, commands };
}

describe('ConferenceService.control', () => {
  test('host mutes a member in FreeSWITCH and the roster reflects it', async () => {
    const { svc, roomId, name, commands } = setup();
    expect(await svc.control(roomId, '1001', { action: 'mute', target: '1002', muted: true })).toBeNull();
    expect(commands).toEqual([`${name} mute 2`]);
    expect(svc.snapshot(roomId)!.participants.find((p) => p.extension === '1002')!.muted).toBe(true);
  });

  test('only the member can unmute themselves', async () => {
    const { svc, roomId, commands } = setup();
    await svc.control(roomId, '1001', { action: 'mute', target: '1002', muted: true });
    expect(await svc.control(roomId, '1001', { action: 'mute', target: '1002', muted: false })).not.toBeNull();
    expect(await svc.control(roomId, '1002', { action: 'mute', target: '1002', muted: false })).toBeNull();
    expect(commands.at(-1)).toEndWith('unmute 2');
  });

  test('non-hosts cannot deafen, remove, lock or record', async () => {
    const { svc, roomId, commands } = setup();
    for (const c of [
      { action: 'deaf', target: '1001', deaf: true },
      { action: 'kick', target: '1001' },
      { action: 'lock', locked: true },
      { action: 'record', recording: true },
    ] as const) {
      expect(await svc.control(roomId, '1002', c)).not.toBeNull();
    }
    expect(commands).toEqual([]);
  });

  test('outsiders and members who have not joined are rejected', async () => {
    const { svc, roomId } = setup();
    expect(await svc.control(roomId, '9999', { action: 'lock', locked: true })).not.toBeNull();
    expect(await svc.control(roomId, '1001', { action: 'mute', target: '1003', muted: true })).not.toBeNull();
  });

  test('kick hangs up the member; lock and record toggle room state', async () => {
    const { svc, roomId, name, commands } = setup();
    await svc.control(roomId, '1001', { action: 'kick', target: '1002' });
    await svc.control(roomId, '1001', { action: 'lock', locked: true });
    await svc.control(roomId, '1001', { action: 'record', recording: true });
    await svc.control(roomId, '1001', { action: 'record', recording: false });
    expect(commands).toEqual([
      `${name} hup 2`,
      `${name} lock`,
      `${name} recording start /rec/conference/${roomId}/1.wav`,
      `${name} recording stop /rec/conference/${roomId}/1.wav`,
    ]);
    expect(svc.isLocked(roomId)).toBe(true);
    expect(svc.snapshot(roomId)!.recording).toBe(false);
  });

  test('a failed media command leaves the roster unchanged', async () => {
    const { svc, roomId } = setup({ fail: true });
    expect(await svc.control(roomId, '1001', { action: 'lock', locked: true })).not.toBeNull();
    expect(svc.isLocked(roomId)).toBe(false);
  });

  test('the longest-joined member becomes host when the host leaves', () => {
    const { svc, roomId } = setup();
    svc.markLeft(roomId, '1001');
    const snap = svc.snapshot(roomId)!;
    expect(snap.hostExtension).toBe('1002');
    expect(snap.participants.find((p) => p.extension === '1002')!.isHost).toBe(true);
  });
});

describe('ConferenceService.admit', () => {
  test('rooms get a 6-digit id and a 6-digit PIN', () => {
    const { svc, roomId } = setup();
    expect(roomId).toMatch(/^\d{6}$/);
    expect(svc.getRoom(roomId)!.pin).toMatch(/^\d{6}$/);
  });

  test('only the host and invited members get in', () => {
    const { svc, roomId } = setup();
    expect(svc.admit(roomId, '1003', -1)).toBe('ok');
    expect(svc.admit(roomId, '9999', -1)).toBe('not_invited');
    expect(svc.admit('000000', '1001', -1)).toBe('not_found');
  });

  test('a locked or full room refuses newcomers but lets members reconnect', async () => {
    const { svc, roomId } = setup();
    expect(svc.admit(roomId, '1003', 2)).toBe('full');
    await svc.control(roomId, '1001', { action: 'lock', locked: true });
    expect(svc.admit(roomId, '1003', -1)).toBe('locked');
    expect(svc.admit(roomId, '1002', -1)).toBe('ok');
  });
});

describe('invitations', () => {
  const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

  function room(ttl = 1000) {
    const svc = new ConferenceService({ inviteTtlMs: ttl });
    const ended: string[] = [];
    svc.on('invite_ended', (_roomId: string, ext: string) => ended.push(ext));
    const { id } = svc.createRoom('1001', 'Alice');
    svc.markJoined(id, '1001', 'Alice', '1');
    svc.addInvite(id, '1002', 'Bob', { extension: '1001', name: 'Alice' });
    return { svc, id, ended };
  }

  test('an unanswered invite expires and the invitee is told', async () => {
    const { svc, id, ended } = room(20);
    await sleep(40);
    expect(svc.getRoom(id)!.participants.has('1002')).toBe(false);
    expect(ended).toEqual(['1002']);
  });

  test('dialing in stops the invite from expiring', async () => {
    const { svc, id, ended } = room(20);
    svc.markRinging(id, '1002');
    await sleep(40);
    expect(svc.getRoom(id)!.participants.get('1002')!.state).toBe('ringing');
    expect(ended).toEqual([]);
  });

  test('the host can cancel a pending invite', async () => {
    const { svc, id, ended } = room();
    svc.attachMedia({ conferenceCommand: async () => true, conferenceRecordingPath: () => '' });
    expect(await svc.control(id, '1001', { action: 'kick', target: '1002' })).toBeNull();
    expect(svc.getRoom(id)!.participants.has('1002')).toBe(false);
    expect(ended).toEqual(['1002']);
  });

  test('pending invites are listed for redelivery with who sent them', () => {
    const { svc, id } = room();
    expect(svc.pendingInvites('1002')).toEqual([{ roomId: id, name: 'Conference', from: '1001', fromName: 'Alice' }]);
    expect(svc.pendingInvites('1001')).toEqual([]);
  });

  test('a decline before the host dials in does not close the room', () => {
    const svc = new ConferenceService();
    const { id } = svc.createRoom('1001', 'Alice');
    svc.addInvite(id, '1002', 'Bob', { extension: '1001', name: 'Alice' });
    svc.markLeft(id, '1002');
    expect(svc.getRoom(id)).toBeDefined();
    svc.closeRoom(id);
  });
});

describe('parseConferenceControl', () => {
  test('accepts well-formed controls and rejects the rest', () => {
    expect(parseConferenceControl({ action: 'mute', target: '1002', muted: true })).toEqual({ action: 'mute', target: '1002', muted: true });
    expect(parseConferenceControl({ action: 'mute', target: '1002', muted: 'yes' })).toBeNull();
    expect(parseConferenceControl({ action: 'kick' })).toBeNull();
    expect(parseConferenceControl({ action: 'lock', locked: false })).toEqual({ action: 'lock', locked: false });
    expect(parseConferenceControl({ action: 'drop_table' })).toBeNull();
  });
});
