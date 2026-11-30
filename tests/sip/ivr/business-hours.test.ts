import { describe, expect, test } from 'bun:test';
import { runFlow } from '@/sip/ivr/flow-runner';
import type { BusinessHoursStatus, BusinessSchedule } from '@/sip/ivr/flow-runner';
import type { IvrFlowGraph } from '@/sip/ivr/flow.types';
import { AvailabilityService, BusinessHoursService } from '@/modules/routing';
import type { BusinessHoursPolicy } from '@/modules/routing';

const media = {
  play: async () => {},
  collect: async () => '',
  collectDigits: async () => '',
  voicemail: async () => {},
  transfer: async () => true,
  isHungUp: () => false,
};

function graph(withHoliday: boolean): IvrFlowGraph {
  return {
    id: 'f', name: 'hours', extension: '5000', enabled: true,
    nodes: [
      { id: 's', data: { kind: 'start' } },
      { id: 'bh', data: { kind: 'business_hours' } },
      { id: 'open', data: { kind: 'transfer', department: 'sales' } },
      { id: 'closed', data: { kind: 'voicemail' } },
      { id: 'holiday', data: { kind: 'hangup' } },
    ],
    edges: [
      { source: 's', target: 'bh' },
      { source: 'bh', target: 'open', sourceHandle: 'open' },
      { source: 'bh', target: 'closed', sourceHandle: 'closed' },
      ...(withHoliday ? [{ source: 'bh', target: 'holiday', sourceHandle: 'holiday' }] : []),
    ],
  };
}

const run = (g: IvrFlowGraph, schedule?: BusinessSchedule) =>
  runFlow(g, { callId: 'c', callerNumber: '1001', dialedNumber: '5000' }, media, {
    connectors: { run: async () => ({ ok: true }) },
    schedule,
  });

const fixed = (status: BusinessHoursStatus): BusinessSchedule => ({ businessHoursStatus: async () => status });

describe('business hours node', () => {
  test('follows the branch for the current status', async () => {
    expect(await run(graph(true), fixed('open'))).toBe('transferred');
    expect(await run(graph(true), fixed('closed'))).toBe('voicemail');
    expect(await run(graph(true), fixed('holiday'))).toBe('hangup');
  });

  test('holiday falls back to closed when no holiday edge is wired', async () => {
    expect(await run(graph(false), fixed('holiday'))).toBe('voicemail');
  });

  test('no schedule or a failing schedule counts as open', async () => {
    expect(await run(graph(true))).toBe('transferred');
    expect(await run(graph(true), { businessHoursStatus: async () => { throw new Error('db down'); } })).toBe('transferred');
  });
});

describe('BusinessHoursService.status', () => {
  const policy: BusinessHoursPolicy = {
    timezone: 'UTC',
    enabled: true,
    windows: [{ dayOfWeek: 1, startMinute: 9 * 60, endMinute: 18 * 60 }],
    exceptions: [
      { date: '2026-12-07', closedAllDay: true, startMinute: null, endMinute: null },
      { date: '2026-12-14', closedAllDay: false, startMinute: 10 * 60, endMinute: 12 * 60 },
    ],
  };
  const service = (p: BusinessHoursPolicy | null) => new BusinessHoursService({ getPolicy: async () => p } as any);
  const monday = (date: number, hour: number) => new Date(Date.UTC(2026, 11, date, hour, 0));

  test('weekly windows decide open vs closed', async () => {
    expect(await service(policy).status(monday(21, 10))).toBe('open');
    expect(await service(policy).status(monday(21, 19))).toBe('closed');
  });

  test('a closed-all-day exception is a holiday; special hours stay open/closed', async () => {
    expect(await service(policy).status(monday(7, 10))).toBe('holiday');
    expect(await service(policy).status(monday(14, 11))).toBe('open');
    expect(await service(policy).status(monday(14, 15))).toBe('closed');
  });

  test('isOpen keeps its meaning and a missing/disabled policy is open', async () => {
    expect(await service(policy).isOpen(monday(7, 10))).toBe(false);
    expect(await service(null).status(monday(21, 3))).toBe('open');
    expect(await service({ ...policy, enabled: false }).status(monday(21, 3))).toBe('open');
  });

  test('evaluates hours, weekday and holiday date in the policy timezone', async () => {
    const kolkata = { ...policy, timezone: 'Asia/Kolkata' };
    // 04:00 UTC Monday = 09:30 IST Monday (open); 13:00 UTC = 18:30 IST (closed).
    expect(await service(kolkata).status(monday(21, 4))).toBe('open');
    expect(await service(kolkata).status(monday(21, 13))).toBe('closed');
    // 20:00 UTC Sunday 6 Dec = 01:30 IST Monday 7 Dec → that date's holiday applies.
    expect(await service(kolkata).status(new Date(Date.UTC(2026, 11, 6, 20, 0)))).toBe('holiday');
  });

  test('follows daylight saving in the policy timezone', async () => {
    const ny = { ...policy, timezone: 'America/New_York', exceptions: [] };
    // 13:30 UTC = 09:30 EDT on Mon 6 Jul (open) but 08:30 EST on Mon 21 Dec (closed).
    expect(await service(ny).status(new Date(Date.UTC(2026, 6, 6, 13, 30)))).toBe('open');
    expect(await service(ny).status(new Date(Date.UTC(2026, 11, 21, 13, 30)))).toBe('closed');
  });

  test('an unknown timezone falls back to server local time', async () => {
    const local = new Date(2026, 11, 21, 10, 0);
    expect(await service({ ...policy, timezone: 'Mars/Olympus' }).status(local)).toBe('open');
  });
});

describe('AvailabilityService', () => {
  test('evaluates each window in its own timezone', async () => {
    const svc = new AvailabilityService({
      getByExtension: async () => [
        { extension: '1001', dayOfWeek: 1, startMinute: 9 * 60, endMinute: 17 * 60, timezone: 'Asia/Kolkata', enabled: true },
      ],
    } as any);
    expect(await svc.isWithinUserHours('1001', new Date(Date.UTC(2026, 11, 21, 4, 0)))).toBe(true);
    expect(await svc.isWithinUserHours('1001', new Date(Date.UTC(2026, 11, 21, 12, 0)))).toBe(false);
  });
});
