import { describe, it, expect } from 'vitest';
import { withLocalAllDay } from './allDayEvent';

describe('withLocalAllDay (#315)', () => {
  // Read with new Date(), "2027-04-01T00:00:00Z" is March 31 west of Greenwich.
  it('turns the dates of an all-day event into local midnight and leaves a timed event alone', () => {
    const event = { start: '2027-04-01T00:00:00Z', end: '2027-04-02T00:00:00Z' };
    const local = withLocalAllDay({ ...event, all_day: true });
    expect([new Date(local.start), new Date(local.end)]).toEqual([new Date(2027, 3, 1), new Date(2027, 3, 2)]);
    expect(withLocalAllDay({ ...event, all_day: false })).toEqual({ ...event, all_day: false });
  });
});
