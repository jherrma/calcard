/**
 * Display helpers for contact dates (#254): the dashboard widget and the
 * settings page. Pure functions; auto-imported from `utils/`.
 */
import type { UpcomingContactDate } from '~/types/contacts';

/** "Today", "Tomorrow" or "In N days". */
export function contactDateRelative(daysUntil: number): string {
  if (daysUntil <= 0) return 'Today';
  if (daysUntil === 1) return 'Tomorrow';
  return `In ${daysUntil} days`;
}

/**
 * The second line of an entry: the label and, only when the year is known,
 * the age ("turns 32") for a birthday or the number of years otherwise.
 */
export function contactDateDetail(d: Pick<UpcomingContactDate, 'label' | 'is_birthday' | 'years'>): string {
  if (d.years === null || d.years === undefined) return d.label;
  if (d.is_birthday) return `${d.label} · turns ${d.years}`;
  return `${d.label} · ${d.years} ${d.years === 1 ? 'year' : 'years'}`;
}

/** `YYYY-MM-DD` as a short local date ("Mar 12"), without a time-zone shift. */
export function contactDateShort(isoDate: string, locale?: string): string {
  const [y, m, d] = isoDate.split('-').map(Number);
  if (!y || !m || !d) return isoDate;
  return new Date(y, m - 1, d).toLocaleDateString(locale, { month: 'short', day: 'numeric' });
}
