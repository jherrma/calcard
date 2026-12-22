/**
 * All-day events (#315). The API stores and answers an all-day event's `end`
 * exclusively (the day after its last day) and gives both dates as UTC midnight.
 * Pure functions; auto-imported from `utils/`.
 */

/** Local midnight of the day `days` after `d`'s own. Counts calendar days, so a DST change does not shift it. */
export function localDay(d: Date, days = 0): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + days);
}

/**
 * An event as the API answered it, its all-day dates turned into local
 * midnight (no offset): `new Date('2027-04-01T00:00:00Z')` is still March 31
 * west of Greenwich. Every store passes the events it loads through this, so
 * the rest of the app can read `start` and `end` with `new Date()`. A timed
 * event is returned as it is.
 */
export function withLocalAllDay<T extends { start: string; end: string; all_day: boolean }>(event: T): T {
  if (!event.all_day) return event;
  const local = (value: string) => `${value.slice(0, 10)}T00:00:00`;
  return { ...event, start: local(event.start), end: local(event.end) };
}

/**
 * The last day of an all-day event that starts at `start` and ends (exclusive)
 * at `end`: what the user is shown and picks. Also for a timed event about to
 * become all-day: one that ends at midnight does not reach into the next day.
 */
export function lastAllDay(start: Date, end: Date): Date {
  const last = localDay(new Date(end.getTime() - 1));
  const first = localDay(start);
  return last < first ? first : last;
}
