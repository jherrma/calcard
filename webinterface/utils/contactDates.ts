/**
 * Helpers for contact dates: display (#254: the dashboard widget and the
 * contact page) and the rows of the contact form (#274). Pure functions;
 * auto-imported from `utils/`.
 */
import type { Contact, ContactDate, ContactDateReminder, UpcomingContactDate } from '~/types/contacts';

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
export function contactDateDetail(d: Pick<UpcomingContactDate, 'label' | 'kind' | 'years'>): string {
  if (d.years === null || d.years === undefined) return d.label;
  if (d.kind === 'birthday') return `${d.label} · turns ${d.years}`;
  return `${d.label} · ${d.years} ${d.years === 1 ? 'year' : 'years'}`;
}

/** `YYYY-MM-DD` as a short local date ("Mar 12"), without a time-zone shift. */
export function contactDateShort(isoDate: string, locale?: string): string {
  const [y, m, d] = isoDate.split('-').map(Number);
  if (!y || !m || !d) return isoDate;
  return new Date(y, m - 1, d).toLocaleDateString(locale, { month: 'short', day: 'numeric' });
}

/**
 * The dates the contact page lists beside its birthday section: all but the
 * birthday. `kind` decides, never the label: a date labelled "Birthday" that is
 * not the vCard's BDAY is an ordinary date.
 */
export function contactDatesBesideBirthday(contact: Pick<Contact, 'dates'>): ContactDate[] {
  return (contact.dates ?? []).filter(d => d.kind !== 'birthday');
}

/**
 * The birthday as the server reads it: `YYYY-MM-DD`, or `--MM-DD` without a
 * year. `contact.birthday` says the same since #315 (before, it was the raw BDAY
 * with its placeholder year `0000` or `1604`, #284); it is used only when the
 * server could not read a date from the BDAY. The contact page shows it.
 */
export function contactBirthday(contact: Pick<Contact, 'birthday' | 'dates'>): string | undefined {
  return contact.dates?.find(d => d.kind === 'birthday')?.date ?? contact.birthday;
}

/** The one label the contact form offers; anything else is the user's own text. */
export const ANNIVERSARY_LABEL = 'Anniversary';

/** The server's cap for a new label, in characters (code points). */
const MAX_DATE_LABEL_LENGTH = 100;

/** One contact date, the birthday included, as the contact form edits it (#274, #309). Day and year are the typed text. */
export interface ContactDateRow {
  /** Identifies the row while the form is open. */
  key: number;
  /** The date as the server sent it; absent for a row the user added. */
  original?: ContactDate;
  /** The row of the form's Birthday field, which has no label to edit. */
  isBirthday?: boolean;
  label: string;
  day: string;
  /** 1 to 12, or null while none is picked. */
  month: number | null;
  /** Empty: the date has no year. */
  year: string;
  yearly: boolean;
  /** `default` stands for the API's null, which a Select cannot show as an option. */
  reminder: ContactDateReminder | 'default';
}

/** The form row of a stored date, or an empty one. */
export function contactDateRow(key: number, original?: ContactDate): ContactDateRow {
  const [, year = '', month = '', day = ''] = /^(\d{4}|-)-(\d{2})-(\d{2})$/.exec(original?.date ?? '') ?? [];
  return {
    key,
    original,
    label: original?.label ?? '',
    day: day && String(Number(day)),
    month: month ? Number(month) : null,
    year: year === '-' ? '' : year,
    yearly: original?.yearly ?? true,
    reminder: original?.reminder ?? 'default',
  };
}

/**
 * The row of the form's Birthday field: the birthday the server read, or empty.
 * A birthday the server cannot read stays empty and is kept until one is entered.
 */
export function contactBirthdayRow(contact?: Pick<Contact, 'dates'>): ContactDateRow {
  const stored = contact?.dates?.find(d => d.kind === 'birthday');
  return { ...contactDateRow(-1, stored), label: stored?.label ?? 'Birthday', isBirthday: true };
}

/** An added row nothing was entered in, or a birthday without a date; the form drops it. */
export function isBlankContactDateRow(row: ContactDateRow): boolean {
  return !row.day.trim() && row.month === null && !row.year.trim()
    && (!!row.isBirthday || (!row.original && !row.label.trim()));
}

/** The row's date as the API takes it, or null when it is not an existing day. */
function rowDate(row: ContactDateRow): string | null {
  const day = row.day.trim();
  const year = row.year.trim();
  if (!/^\d{1,2}$/.test(day) || row.month === null) return null;
  // 0000 and 1604 mean "no year" in a vCard: the server would drop them.
  if (year && (!/^\d{4}$/.test(year) || year === '0000' || year === '1604')) return null;
  // Without a year Feb 29 exists, as in the leap year 2000. setUTCFullYear,
  // because Date.UTC reads the years 0 to 99 as 19xx.
  const probe = new Date(0);
  probe.setUTCFullYear(year ? Number(year) : 2000, row.month - 1, Number(day));
  if (probe.getUTCMonth() !== row.month - 1 || probe.getUTCDate() !== Number(day)) return null;
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${year || '-'}-${pad(row.month)}-${pad(Number(day))}`;
}

/** What the user has to correct in the row, or undefined. */
export function contactDateRowError(row: ContactDateRow): string | undefined {
  const label = row.label.trim();
  if (!label) return 'Enter a label';
  // A label the contact already has is always accepted.
  if (!row.isBirthday && label !== row.original?.label) {
    if ([...label].length > MAX_DATE_LABEL_LENGTH) return `Use at most ${MAX_DATE_LABEL_LENGTH} characters for the label`;
    if (label.toLowerCase() === 'birthday') return 'Use the Birthday field for the birthday';
  }
  if (!rowDate(row)) return 'Enter an existing day and month; the year has four digits or stays empty';
  return undefined;
}

/**
 * The row (one without an error) as the API takes it. `kind` follows from the
 * label: the server refuses a kind that contradicts it, and without a kind it
 * would take a date labelled "Birthday" for the birthday.
 */
function rowToContactDate(row: ContactDateRow): ContactDate {
  const label = row.label.trim();
  const kind = label.toLowerCase() === ANNIVERSARY_LABEL.toLowerCase() ? 'anniversary' : 'other';
  return {
    label,
    date: rowDate(row)!,
    kind: row.isBirthday ? 'birthday' : kind,
    // A date without a year always recurs.
    yearly: row.isBirthday || !row.year.trim() || row.yearly,
    reminder: row.reminder === 'default' ? null : row.reminder,
  };
}

/** The row still says what the server sent. */
function isUnchangedRow(row: ContactDateRow): boolean {
  const old = row.original;
  if (!old) return false;
  const now = rowToContactDate(row);
  return old.label === now.label && old.date === now.date
    && (old.yearly ?? true) === now.yearly && (old.reminder ?? null) === now.reminder;
}

/**
 * The `dates` to send for the form's rows (the birthday's among them), or
 * undefined when the user changed none. The list replaces every date of the
 * contact, so it carries the unchanged ones as they were read, which the server
 * keeps as stored.
 */
export function changedContactDates(
  contact: Pick<Contact, 'dates'> | undefined,
  rows: ContactDateRow[],
): ContactDate[] | undefined {
  const filled = rows.filter(row => !isBlankContactDateRow(row));
  if (filled.length === (contact?.dates ?? []).length && filled.every(isUnchangedRow)) return undefined;
  return filled.map(row => (isUnchangedRow(row) ? row.original! : rowToContactDate(row)));
}
