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

function harness(entries: string[], admit: (room: string, pin: string) => GuestAdmission) {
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
      conferences: { admitGuest: admit },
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

  test('falls through when conferencing is unavailable', async () => {
    const result = await runFlow(flow, { callId: 'c', callerNumber: '1', dialedNumber: '5000' }, {
      play: async () => {}, collect: async () => '', collectDigits: async () => '',
      voicemail: async () => {}, transfer: async () => true, isHungUp: () => false,
    }, { connectors: { run: async () => ({ ok: true }) } });
    expect(result).toBe('voicemail');
  });
});

describe('ConferenceService.admitGuest', () => {
  test('checks the PIN and treats an unknown room the same as a wrong PIN', () => {
    const svc = new ConferenceService();
    const room = svc.createRoom('1001', 'Alice');
    expect(svc.admitGuest(room.id, room.pin, -1)).toBe('ok');
    expect(svc.admitGuest(room.id, '999999' === room.pin ? '000000' : '999999', -1)).toBe('invalid');
    expect(svc.admitGuest('000000', room.pin, -1)).toBe('invalid');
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
