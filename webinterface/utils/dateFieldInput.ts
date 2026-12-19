/**
 * Parsing of text typed into a date field of the event form.
 *
 * Why the form parses typed text itself: PrimeVue's DatePicker (4.5.5) never
 * commits a typed value in 24-hour format. With the time shown its parser
 * reads `ampm.toLowerCase()` although no AM/PM is in the text, throws, and
 * swallows the error. The field then shows the typed date while the form still
 * holds the old one.
 *
 * Auto-imported by Nuxt (files under `utils/`) - call these without an import.
 */

/** The `date-format` of the event form's Start and End fields: `YYYY-MM-DD`. */
export const DATE_FIELD_FORMAT = 'yy-mm-dd';

const TYPED_DATE = /^(\d{4})-(\d{2})-(\d{2})$/;
const TYPED_DATE_TIME = /^(\d{4})-(\d{2})-(\d{2})\s+(\d{2}):(\d{2})(?:\s+([ap])m)?$/i;

/** The local midnight of year-month-day, or null when that day does not exist. */
function localDay(year: number, month: number, day: number): Date | null {
  const date = new Date(year, month - 1, day);
  const isRealDate = date.getFullYear() === year && date.getMonth() === month - 1 && date.getDate() === day;
  return isRealDate ? date : null;
}

/**
 * Parses the `2026-12-01` of an all-day field into its local midnight. Returns
 * null for anything else. Like `parseTypedDateTime`, every part must have its
 * full width, exactly as the field displays it.
 */
export function parseTypedDate(text: string): Date | null {
  const match = TYPED_DATE.exec(text.trim());
  if (!match) return null;

  return localDay(Number(match[1]), Number(match[2]), Number(match[3]));
}

/**
 * Parses `2026-12-01 09:30`, or `2026-12-01 09:30 PM` on the 12-hour clock,
 * into a local Date. Returns null for anything else.
 *
 * Every part must have its full width, exactly as the field displays it. That
 * is deliberate: once a typed value is complete the picker rewrites the field
 * text, so accepting `2026-12-1 09:30` would rewrite it to `2026-12-01 09:30`
 * while a day is still being corrected with Backspace, and the next digit
 * would land after the time.
 */
export function parseTypedDateTime(text: string, hourFormat: '12' | '24'): Date | null {
  const match = TYPED_DATE_TIME.exec(text.trim());
  if (!match) return null;

  const minutes = Number(match[5]);
  let hours = Number(match[4]);
  const meridiem = match[6]?.toLowerCase();

  const date = localDay(Number(match[1]), Number(match[2]), Number(match[3]));
  if (!date) return null;

  if (meridiem) {
    if (hours > 12) return null;
    hours = (hours % 12) + (meridiem === 'p' ? 12 : 0);
  } else if (hourFormat === '12' || hours > 23) {
    return null;
  }
  if (minutes > 59) return null;

  date.setHours(hours, minutes, 0, 0);
  return date;
}

/**
 * The error a Start or End field shows while its text is not a date. An all-day
 * field shows the date only (`YYYY-MM-DD`), whatever the clock.
 */
export function dateFieldFormatError(hourFormat: '12' | '24', allDay = false): string {
  if (allDay) return 'Use the format YYYY-MM-DD';
  return hourFormat === '12' ? 'Use the format YYYY-MM-DD hh:mm AM/PM' : 'Use the format YYYY-MM-DD HH:MM';
}

/**
 * True when a Start or End field holds text that is not a date, such as the
 * incomplete `2026-12-0`: a date and time, or with `allDay` a date only. Empty
 * text is not this case: the field is then empty, and the form reports a
 * missing date instead.
 */
export function isIncompleteDateText(text: string, hourFormat: '12' | '24', allDay = false): boolean {
  const trimmed = text.trim();
  if (trimmed === '') return false;
  return allDay ? !parseTypedDate(trimmed) : !parseTypedDateTime(trimmed, hourFormat);
}

/** The part of a PrimeVue DatePicker that `keepFocusInTheField` works on. */
export interface DateFieldPicker {
  focused: boolean;
  preventFocus: boolean;
  initFocusableCell: () => void;
}

/**
 * Keeps the focus in the date field for as long as the field is focused.
 *
 * PrimeVue's DatePicker (4.5.5) moves the focus into its popup from a timer it
 * arms after each re-render. A flag is meant to stop that, but it covers only
 * the first timer: when the picker re-renders twice before that runs (the popup
 * opens on the first keystroke, the completed date changes the value), the
 * second one pulls the focus out of the field, and Enter and the keystrokes
 * after it go to the popup. Entering the popup on purpose (a click on a day,
 * Arrow Down) blurs the field first or bypasses this code, so with the field
 * focused the popup must never take the focus: hold the flag for as long as it
 * is.
 */
export function keepFocusInTheField(picker: DateFieldPicker | null | undefined): void {
  if (!picker) return;

  const initFocusableCell = picker.initFocusableCell;

  picker.initFocusableCell = function (this: DateFieldPicker) {
    if (this.focused) this.preventFocus = true;
    initFocusableCell.call(this);
  };
}

/** The part of a PrimeVue DatePicker that `commitCompleteDatesOnly` works on. */
export interface DateOnlyPicker {
  showTime: boolean;
  timeOnly: boolean;
  hourFormat: string;
  parseValue: (text: string) => unknown;
}

/**
 * Lets a Start or End field commit typed text only once it is complete: a
 * full-width `YYYY-MM-DD` in a date-only field (all-day), and what
 * `parseTypedDateTime` accepts in a field that shows a time.
 *
 * PrimeVue's DatePicker (4.5.5) reads a one-digit day: `2026-12-2`, typed on
 * the way to `2026-12-20`, is the 2nd to it. It commits that at once and
 * rewrites the field to `2026-12-02` under the cursor, so the next digit makes
 * it `2026-12-002`, which is no date, and the form kept the 2nd. The same
 * happens with a time on the 12-hour clock (`2026-12-2 11:00 AM`); on the
 * 24-hour clock its parser fails on its own. Here its parser refuses text that
 * is not complete, the way it already refuses `2026-12-0`, and the picker
 * leaves the field alone until it is. A time-only picker is not touched.
 */
export function commitCompleteDatesOnly(picker: DateOnlyPicker | null | undefined): void {
  if (!picker) return;

  const parseValue = picker.parseValue;

  picker.parseValue = function (this: DateOnlyPicker, text: string) {
    if (!this.timeOnly && text && text.trim() !== '') {
      const complete = this.showTime
        ? parseTypedDateTime(text, this.hourFormat === '12' ? '12' : '24')
        : parseTypedDate(text);
      if (!complete) throw new Error('Incomplete date');
    }
    return parseValue.call(this, text);
  };
}

/** The part of a PrimeVue DatePicker that `closeOnOutsideClickAtOnce` works on. */
export interface DatePickerPopup {
  onOverlayEnter: (el: HTMLElement) => void;
  bindOutsideClickListener: () => void;
}

/**
 * Makes a click outside the popup close it from the moment it opens.
 *
 * PrimeVue's DatePicker (4.5.5) starts listening for a mousedown outside its
 * popup only when the popup's enter transition has ended (`onAfterEnter`). A
 * click on another field before that, such as Title right after a date field
 * was clicked, is missed: the popup stays open while the focus is elsewhere,
 * until the next click outside it, and when it opened upwards over the Title
 * field that next click on Title picks a day instead. Listening from the
 * start of the transition closes it on that first click. The listener is the
 * picker's own: it ignores clicks on the field and in the popup, binds only
 * once, and is removed when the popup leaves.
 */
export function closeOnOutsideClickAtOnce(picker: DatePickerPopup | null | undefined): void {
  if (!picker) return;

  const onOverlayEnter = picker.onOverlayEnter;

  picker.onOverlayEnter = function (this: DatePickerPopup, el: HTMLElement) {
    onOverlayEnter.call(this, el);
    this.bindOutsideClickListener();
  };
}
