import { describe, expect, test } from 'bun:test';
import { runFlow } from '@/sip/ivr/flow-runner';
import type { FlowRunnerHandlers } from '@/sip/ivr/flow-runner';
import type { GuestAdmission } from '@/sip/ivr/flow-context';
import type { IvrFlowGraph } from '@/sip/ivr/flow.types';
import { ConferenceService } from '@/services/conference.service';

const flow: IvrFlowGraph = {
  id: 'f', name: 'conf', extension: '5000', enabled: true,
  nodes: [
    { id: 's', data: { kind: 'start' } },
    { id: 'c', data: { kind: 'conference_join', tries: 2 } },
    { id: 'vm', data: { kind: 'voicemail' } },
  ],
  edges: [
    { source: 's', target: 'c' },
    { source: 'c', target: 'vm', sourceHandle: 'failed' },
  ],
};

function harness(entries: string[], admit: (room: string, pin: string) => GuestAdmission, blocked = false) {
  const admitAsync = async (room: string, pin: string) => admit(room, pin);
  const played: string[] = [];
  const joined: string[] = [];
  const queue = [...entries];
  const media: FlowRunnerHandlers = {
    play: async (f) => { played.push(f); },
    collect: async () => '',
    collectDigits: async () => queue.shift() ?? '',
    voicemail: async () => {},
    transfer: async () => true,
    joinConference: async (roomId) => { joined.push(roomId); return true; },
    isHungUp: () => false,
  };
  const run = () =>
    runFlow(flow, { callId: 'c', callerNumber: '+15550001', dialedNumber: '5000' }, media, {
      connectors: { run: async () => ({ ok: true }) },
      conferences: { admitGuest: admitAsync, callerBlocked: async () => blocked },
    });
  return { run, played, joined };
}

describe('conference_join node', () => {
  test('a correct room number and PIN joins the room until hangup', async () => {
    const h = harness(['482913', '650211'], (r, p) => (r === '482913' && p === '650211' ? 'ok' : 'invalid'));
    expect(await h.run()).toBe('completed');
    expect(h.joined).toEqual(['482913']);
  });

  test('a wrong entry is retried, then takes the failed branch', async () => {
    const h = harness(['111111', '000000', '222222', '000000'], () => 'invalid');
    expect(await h.run()).toBe('voicemail');
    expect(h.joined).toEqual([]);
    expect(h.played.filter((p) => p.includes('not valid'))).toHaveLength(2);
  });

  test('a locked room is announced and not retried', async () => {
    const h = harness(['482913', '650211'], () => 'locked');
    expect(await h.run()).toBe('voicemail');
    expect(h.played).toContain('say:This conference is locked.');
  });

  test('a locked-out caller is told to try later without being asked for digits', async () => {
    const h = harness(['482913', '650211'], () => 'ok', true);
    expect(await h.run()).toBe('voicemail');
    expect(h.played).toEqual(['say:Too many incorrect attempts. Please try again later.']);
    expect(h.joined).toEqual([]);
  });

  test('getting locked out mid-call stops the retries', async () => {
    const h = harness(['111111', '000000', '222222', '000000'], () => 'blocked');
    expect(await h.run()).toBe('voicemail');
    expect(h.played).toEqual(['say:Too many incorrect attempts. Please try again later.']);
  });

  test('falls through when conferencing is unavailable', async () => {
    const result = await runFlow(flow, { callId: 'c', callerNumber: '1', dialedNumber: '5000' }, {
      play: async () => {}, collect: async () => '', collectDigits: async () => '',
      voicemail: async () => {}, transfer: async () => true, isHungUp: () => false,
    }, { connectors: { run: async () => ({ ok: true }) } });
    expect(result).toBe('voicemail');
  });
});

describe('ConferenceService.admitGuest', () => {
  const wrong = (pin: string) => (pin === '999999' ? '000000' : '999999');

  test('checks the PIN and treats an unknown room the same as a wrong PIN', async () => {
    const svc = new ConferenceService();
    const room = svc.createRoom('1001', 'Alice');
    const admit = (roomId: string, pin: string) => svc.admitGuest({ roomId, pin, caller: '+15550001', maxMembers: -1 });
    expect(await admit(room.id, room.pin)).toBe('ok');
    expect(await admit(room.id, wrong(room.pin))).toBe('invalid');
    expect(await admit('000000', room.pin)).toBe('invalid');
    svc.closeRoom(room.id);
  });

  test('too many wrong entries lock that number out, even with the right PIN, but not others', async () => {
    const svc = new ConferenceService({ pinMaxFailures: 3 });
    const room = svc.createRoom('1001', 'Alice');
    const admit = (pin: string, caller = '+15550001') => svc.admitGuest({ roomId: room.id, pin, caller, maxMembers: -1 });
    expect(await admit(wrong(room.pin))).toBe('invalid');
    expect(await admit(wrong(room.pin))).toBe('invalid');
    expect(await admit(wrong(room.pin))).toBe('blocked');
    expect(await admit(room.pin)).toBe('blocked');
    expect(await svc.guestBlocked('+15550001')).toBe(true);
    expect(await admit(room.pin, '+15550002')).toBe('ok');
    svc.closeRoom(room.id);
  });

  test('a correct entry clears earlier mistakes', async () => {
    const svc = new ConferenceService({ pinMaxFailures: 2 });
    const room = svc.createRoom('1001', 'Alice');
    const admit = (pin: string) => svc.admitGuest({ roomId: room.id, pin, caller: '+15550001', maxMembers: -1 });
    expect(await admit(wrong(room.pin))).toBe('invalid');
    expect(await admit(room.pin)).toBe('ok');
    expect(await admit(wrong(room.pin))).toBe('invalid');
    svc.closeRoom(room.id);
  });

  test('the lockout expires', async () => {
    const svc = new ConferenceService({ pinMaxFailures: 1, pinLockoutMs: 20 });
    const room = svc.createRoom('1001', 'Alice');
    expect(await svc.admitGuest({ roomId: room.id, pin: wrong(room.pin), caller: '', maxMembers: -1 })).toBe('blocked');
    expect(await svc.guestBlocked('')).toBe(true);
    await new Promise((r) => setTimeout(r, 40));
    expect(await svc.guestBlocked('')).toBe(false);
    svc.closeRoom(room.id);
  });

  test('a phone guest shows up as connecting, then joined, then leaves', () => {
    const svc = new ConferenceService();
    const room = svc.createRoom('1001', 'Alice');
    svc.markJoined(room.id, '1001', 'Alice', '1');
    svc.addGuest(room.id, '+15550001', '+15550001');
    expect(svc.getRoom(room.id)!.participants.get('+15550001')!.state).toBe('ringing');
    svc.markJoined(room.id, '+15550001', '+15550001', '2');
    svc.markLeft(room.id, '+15550001');
    expect(svc.getRoom(room.id)!.participants.has('+15550001')).toBe(false);
    svc.closeRoom(room.id);
  });
});
