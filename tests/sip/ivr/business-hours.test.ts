import { describe, expect, test } from 'bun:test';
import { runFlow } from '@/sip/ivr/flow-runner';
import type { BusinessHoursStatus, BusinessSchedule } from '@/sip/ivr/flow-runner';
import type { IvrFlowGraph } from '@/sip/ivr/flow.types';
import { BusinessHoursService } from '@/modules/routing';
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
  const monday = (date: number, hour: number) => new Date(2026, 11, date, hour, 0);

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
});
