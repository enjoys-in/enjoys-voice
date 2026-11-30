import type { BusinessHoursRepository } from '../contracts/BusinessHoursRepository';
import { wallClock } from '../domain/wall-clock';

export type BusinessHoursStatus = 'open' | 'closed' | 'holiday';

export class BusinessHoursService {
  constructor(private readonly repo: BusinessHoursRepository) {}

  async isOpen(now: Date): Promise<boolean> {
    return (await this.status(now)) === 'open';
  }

  /**
   * Evaluated in the policy's timezone. `holiday` = a date exception closes the
   * whole day; no/disabled policy = always open.
   */
  async status(now: Date): Promise<BusinessHoursStatus> {
    const policy = await this.repo.getPolicy();
    if (!policy || !policy.enabled) return 'open';

    const { dayOfWeek, minute, date } = wallClock(now, policy.timezone);

    // A calendar-date exception (holiday / special day) overrides the weekly schedule.
    const exception = policy.exceptions.find((e) => e.date === date);
    if (exception) {
      if (exception.closedAllDay || exception.startMinute == null || exception.endMinute == null) return 'holiday';
      return minute >= exception.startMinute && minute < exception.endMinute ? 'open' : 'closed';
    }

    const open = policy.windows.some((w) => (
      w.dayOfWeek === dayOfWeek && minute >= w.startMinute && minute < w.endMinute
    ));
    return open ? 'open' : 'closed';
  }
}
