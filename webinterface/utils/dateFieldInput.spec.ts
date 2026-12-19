import { describe, it, expect } from 'vitest';
import { parseTypedDate, parseTypedDateTime, keepFocusInTheField, closeOnOutsideClickAtOnce, commitCompleteDatesOnly, isIncompleteDateText, dateFieldFormatError } from './dateFieldInput';
import type { DateFieldPicker } from './dateFieldInput';

const local = (year: number, month: number, day: number, hours: number, minutes: number) =>
  new Date(year, month - 1, day, hours, minutes, 0, 0);

describe('parseTypedDateTime', () => {
  it('reads the 24-hour format the field displays', () => {
    expect(parseTypedDateTime('2026-12-01 09:30', '24')).toEqual(local(2026, 12, 1, 9, 30));
    expect(parseTypedDateTime('  2026-12-01 23:59 ', '24')).toEqual(local(2026, 12, 1, 23, 59));
  });

  it('reads AM and PM in any letter case', () => {
    expect(parseTypedDateTime('2026-12-01 09:30 PM', '12')).toEqual(local(2026, 12, 1, 21, 30));
    expect(parseTypedDateTime('2026-12-01 12:05 am', '12')).toEqual(local(2026, 12, 1, 0, 5));
    expect(parseTypedDateTime('2026-12-01 12:05 Pm', '12')).toEqual(local(2026, 12, 1, 12, 5));
    expect(parseTypedDateTime('2026-12-01 09:30 PM', '24')).toEqual(local(2026, 12, 1, 21, 30));
  });

  it('needs AM or PM on the 12-hour clock', () => {
    expect(parseTypedDateTime('2026-12-01 09:30', '12')).toBeNull();
  });

  it('needs every part at full width, as the field displays it', () => {
    expect(parseTypedDateTime('2026-12-1 09:30', '24')).toBeNull();
    expect(parseTypedDateTime('2026-1-01 09:30', '24')).toBeNull();
    expect(parseTypedDateTime('2026-12-01 9:30', '24')).toBeNull();
    expect(parseTypedDateTime('2026-12-01 09:3', '24')).toBeNull();
  });

  it('refuses anything that is not that format', () => {
    const rejected = ['', '   ', 'tomorrow', '01.12.2026 09:30', '2026-12-01', '2026-12-01 09:30:15', '09:30', '1pm'];

    for (const text of rejected) {
      expect(parseTypedDateTime(text, '24'), text).toBeNull();
    }
  });

  it('refuses a date or a time that does not exist', () => {
    expect(parseTypedDateTime('2026-02-30 10:00', '24')).toBeNull();
    expect(parseTypedDateTime('2026-13-01 10:00', '24')).toBeNull();
    expect(parseTypedDateTime('0099-12-01 10:00', '24')).toBeNull();
    expect(parseTypedDateTime('2026-12-01 24:00', '24')).toBeNull();
    expect(parseTypedDateTime('2026-12-01 09:60', '24')).toBeNull();
    expect(parseTypedDateTime('2026-12-01 13:30 PM', '12')).toBeNull();
  });
});

describe('keepFocusInTheField', () => {
  // A stand-in for the picker's method: it moves the focus to the selected day
  // unless the flag is set, and either way it clears the flag.
  const picker = (options: Partial<DateFieldPicker> = {}) => {
    const target: DateFieldPicker & { focusMoved: boolean } = {
      focused: false,
      preventFocus: false,
      focusMoved: false,
      initFocusableCell() {
        if (!this.preventFocus) this.focusMoved = true;
        this.preventFocus = false;
      },
      ...options,
    };
    keepFocusInTheField(target);
    return target;
  };

  it('stops the popup from taking the focus while the field is focused', () => {
    // The flag is already used up here, as it is when a second timer runs.
    const target = picker({ focused: true });

    target.initFocusableCell();

    expect(target.focusMoved).toBe(false);
    expect(target.preventFocus).toBe(false);
  });

  it('leaves the picker alone once the field is not focused', () => {
    const target = picker();

    target.initFocusableCell();

    expect(target.focusMoved).toBe(true);
  });

  it('still lets the picker guard a focus move itself', () => {
    const target = picker({ preventFocus: true });

    target.initFocusableCell();

    expect(target.focusMoved).toBe(false);
  });

  it('accepts a picker that is not there', () => {
    expect(() => keepFocusInTheField(null)).not.toThrow();
    expect(() => keepFocusInTheField(undefined)).not.toThrow();
  });
});

describe('isIncompleteDateText', () => {
  it('is true for text that is not a date yet', () => {
    expect(isIncompleteDateText('2026-12-0', '24')).toBe(true);
    expect(isIncompleteDateText('2026-12-01 09:3', '24')).toBe(true);
    expect(isIncompleteDateText('2026-12-01 09:30', '12')).toBe(true);
  });

  it('is false for a complete date and for an empty field', () => {
    expect(isIncompleteDateText('2026-12-01 09:30', '24')).toBe(false);
    expect(isIncompleteDateText('2026-12-01 09:30 PM', '12')).toBe(false);
    expect(isIncompleteDateText('', '24')).toBe(false);
    expect(isIncompleteDateText('   ', '24')).toBe(false);
  });
});

describe('dateFieldFormatError', () => {
  it('names the format of the clock in use', () => {
    expect(dateFieldFormatError('24')).toBe('Use the format YYYY-MM-DD HH:MM');
    expect(dateFieldFormatError('12')).toBe('Use the format YYYY-MM-DD hh:mm AM/PM');
  });
});

describe('parseTypedDate', () => {
  it('parses a full-width date into its local midnight', () => {
    expect(parseTypedDate('2026-12-01')).toEqual(new Date(2026, 11, 1));
    expect(parseTypedDate(' 2028-02-29 ')).toEqual(new Date(2028, 1, 29));
  });

  it('refuses incomplete, short and impossible dates and a time', () => {
    expect(parseTypedDate('2026-12-0')).toBeNull();
    expect(parseTypedDate('2026-12-1')).toBeNull();
    expect(parseTypedDate('2026-02-30')).toBeNull();
    expect(parseTypedDate('2026-13-01')).toBeNull();
    expect(parseTypedDate('2026-12-01 09:30')).toBeNull();
    expect(parseTypedDate('')).toBeNull();
  });
});

describe('the all-day date fields', () => {
  it('take a date only, whatever the clock', () => {
    expect(isIncompleteDateText('2026-12-0', '24', true)).toBe(true);
    expect(isIncompleteDateText('2026-12-01 09:30', '24', true)).toBe(true);
    expect(isIncompleteDateText('2026-12-01', '24', true)).toBe(false);
    expect(isIncompleteDateText('2026-12-01', '12', true)).toBe(false);
    expect(isIncompleteDateText('', '12', true)).toBe(false);
  });

  it('name the date-only format', () => {
    expect(dateFieldFormatError('24', true)).toBe('Use the format YYYY-MM-DD');
    expect(dateFieldFormatError('12', true)).toBe('Use the format YYYY-MM-DD');
  });
});

describe('closeOnOutsideClickAtOnce', () => {
  it('listens for a click outside as the popup starts to open, after the picker\'s own work', () => {
    const calls: string[] = [];
    const picker = {
      onOverlayEnter: (_el: HTMLElement) => { calls.push('enter'); },
      bindOutsideClickListener: () => { calls.push('bind'); },
    };

    closeOnOutsideClickAtOnce(picker);
    picker.onOverlayEnter(document.createElement('div'));

    expect(calls).toEqual(['enter', 'bind']);
  });

  it('does nothing without a picker', () => {
    expect(() => closeOnOutsideClickAtOnce(undefined)).not.toThrow();
  });
});

describe('commitCompleteDatesOnly', () => {
  const fakePicker = (showTime: boolean, hourFormat = '24') => {
    const parsed: string[] = [];
    const picker = {
      showTime,
      timeOnly: false,
      hourFormat,
      parseValue(text: string): unknown {
        parsed.push(text);
        return new Date(2026, 11, 2);
      },
    };
    commitCompleteDatesOnly(picker);
    return { picker, parsed };
  };

  it('refuses a short or incomplete date in a date-only field', () => {
    const { picker, parsed } = fakePicker(false);

    expect(() => picker.parseValue('2026-12-2')).toThrow();
    expect(() => picker.parseValue('2026-12-0')).toThrow();
    expect(parsed).toEqual([]);
  });

  it('hands a complete date and an empty field to the picker', () => {
    const { picker, parsed } = fakePicker(false);

    picker.parseValue('2026-12-20');
    picker.parseValue('');

    expect(parsed).toEqual(['2026-12-20', '']);
  });

  it('refuses a short day in a field with a time, on either clock', () => {
    const twelve = fakePicker(true, '12');
    expect(() => twelve.picker.parseValue('2026-12-2 11:00 AM')).toThrow();
    expect(() => twelve.picker.parseValue('2026-12-20 11:00')).toThrow();
    expect(twelve.parsed).toEqual([]);

    const twentyFour = fakePicker(true, '24');
    expect(() => twentyFour.picker.parseValue('2026-12-2 09:30')).toThrow();
    expect(twentyFour.parsed).toEqual([]);
  });

  it('hands a complete date and time to the picker', () => {
    const twelve = fakePicker(true, '12');
    twelve.picker.parseValue('2026-12-20 11:00 AM');
    expect(twelve.parsed).toEqual(['2026-12-20 11:00 AM']);

    const twentyFour = fakePicker(true, '24');
    twentyFour.picker.parseValue('2026-12-20 09:30');
    expect(twentyFour.parsed).toEqual(['2026-12-20 09:30']);
  });
});
