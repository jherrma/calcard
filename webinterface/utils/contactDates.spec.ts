import { describe, expect, it } from 'vitest';
import { contactDateDetail, contactDateRelative, contactDateShort } from './contactDates';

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
});
