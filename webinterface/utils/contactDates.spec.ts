import { describe, expect, it } from 'vitest';
import { contactDateDetail, contactDatesBesideBirthday, contactDateRelative, contactDateShort } from './contactDates';

describe('contact dates (#254)', () => {
  it('says when', () => {
    expect(contactDateRelative(0)).toBe('Today');
    expect(contactDateRelative(1)).toBe('Tomorrow');
    expect(contactDateRelative(12)).toBe('In 12 days');
  });

  it('shows the age only when the year is known', () => {
    expect(contactDateDetail({ label: 'Birthday', is_birthday: true, years: 32 })).toBe('Birthday · turns 32');
    expect(contactDateDetail({ label: 'Birthday', is_birthday: true, years: null })).toBe('Birthday');
    expect(contactDateDetail({ label: 'Wedding anniversary', is_birthday: false, years: 1 })).toBe('Wedding anniversary · 1 year');
    expect(contactDateDetail({ label: 'Anniversary', is_birthday: false, years: 10 })).toBe('Anniversary · 10 years');
  });

  it('formats the date without shifting it', () => {
    expect(contactDateShort('2026-03-12', 'en-US')).toBe('Mar 12');
    expect(contactDateShort('garbage', 'en-US')).toBe('garbage');
  });

  it('lists the dates the birthday section does not show', () => {
    const bday = { label: 'Birthday', date: '1990-01-01', is_birthday: true };
    const custom = { label: 'Birthday', date: '1991-02-02', is_birthday: false };
    expect(contactDatesBesideBirthday({ birthday: '1990-01-01', dates: [bday, custom] })).toEqual([custom]);
    // No BDAY: the labelled birthday is only in `dates`.
    expect(contactDatesBesideBirthday({ dates: [bday] })).toEqual([bday]);
    expect(contactDatesBesideBirthday({})).toEqual([]);
  });
});
