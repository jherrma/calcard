import { describe, expect, it } from 'vitest';
import { contactDateDetail, contactDatesBesideBirthday, contactDateRelative, contactDateShort } from './contactDates';

describe('contact dates (#254)', () => {
  it('says when', () => {
    expect(contactDateRelative(0)).toBe('Today');
    expect(contactDateRelative(1)).toBe('Tomorrow');
    expect(contactDateRelative(12)).toBe('In 12 days');
  });

  it('shows the age only when the year is known', () => {
    expect(contactDateDetail({ label: 'Birthday', kind: 'birthday', years: 32 })).toBe('Birthday · turns 32');
    expect(contactDateDetail({ label: 'Birthday', kind: 'birthday', years: null })).toBe('Birthday');
    expect(contactDateDetail({ label: 'Birthday', kind: 'other', years: 32 })).toBe('Birthday · 32 years');
    expect(contactDateDetail({ label: 'Wedding anniversary', kind: 'other', years: 1 })).toBe('Wedding anniversary · 1 year');
    expect(contactDateDetail({ label: 'Anniversary', kind: 'anniversary', years: 10 })).toBe('Anniversary · 10 years');
  });

  it('formats the date without shifting it', () => {
    expect(contactDateShort('2026-03-12', 'en-US')).toBe('Mar 12');
    expect(contactDateShort('garbage', 'en-US')).toBe('garbage');
  });

  it('lists the dates the birthday section does not show', () => {
    const bday = { label: 'Birthday', date: '1990-01-01', kind: 'birthday' as const };
    const custom = { label: 'Birthday', date: '1991-02-02', kind: 'other' as const };
    expect(contactDatesBesideBirthday({ dates: [bday, custom] })).toEqual([custom]);
    expect(contactDatesBesideBirthday({})).toEqual([]);
  });
});
