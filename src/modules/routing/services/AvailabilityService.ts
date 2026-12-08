import type { AvailabilityRepository } from '../contracts/AvailabilityRepository';
import { wallClock } from '../domain/wall-clock';

export class AvailabilityService {
  constructor(private readonly repo: AvailabilityRepository) {}

  /** Each window is evaluated in its own timezone. */
  async isWithinUserHours(extension: string, now: Date): Promise<boolean> {
    const windows = await this.repo.getByExtension(extension);
    if (!windows.length) return true;

    return windows.some((w) => {
      if (!w.enabled) return false;
      const { dayOfWeek, minute } = wallClock(now, w.timezone);
      return w.dayOfWeek === dayOfWeek && minute >= w.startMinute && minute < w.endMinute;
    });
  }
}
