// @vitest-environment nuxt
import { describe, it, expect } from 'vitest';
import { mount } from '@vue/test-utils';
import UpcomingDatesCard from './UpcomingDatesCard.vue';
import type { UpcomingContactDate } from '~/types/contacts';

// SCOPE: the dashboard's upcoming birthdays and contact dates (#254): label,
// name and date per entry, the age only when the year is known, the server's
// order kept, an empty state, and selecting an entry.

function date(over: Partial<UpcomingContactDate>): UpcomingContactDate {
  return {
    contact_id: 'c1', name: 'John Doe', address_book_id: 'ab', address_book_name: 'Friends',
    label: 'Birthday', is_birthday: true, date: '1994-03-12', next_occurrence: '2026-03-12',
    years: 32, days_until: 0, ...over,
  };
}

describe('UpcomingDatesCard (#254)', () => {
  it('lists each date with name, label, date and the age when known, in the given order', () => {
    const wrapper = mount(UpcomingDatesCard, {
      props: {
        days: 30,
        dates: [
          date({}),
          date({ contact_id: 'c2', name: 'Jane Roe', label: 'Wedding anniversary', is_birthday: false, years: 10, days_until: 1, next_occurrence: '2026-03-13' }),
          date({ contact_id: 'c3', name: 'No Year', date: '--03-20', years: null, days_until: 8, next_occurrence: '2026-03-20' }),
        ],
      },
    });
    const items = wrapper.findAll('li');
    expect(items).toHaveLength(3);
    expect(items[0]!.text()).toContain('John Doe');
    expect(items[0]!.text()).toContain('Birthday · turns 32');
    expect(items[0]!.text()).toContain('Today');
    expect(items[1]!.text()).toContain('Wedding anniversary · 10 years');
    expect(items[1]!.text()).toContain('Tomorrow');
    expect(items[2]!.text()).toContain('No Year');
    expect(items[2]!.text()).not.toContain('turns');
    expect(items[2]!.text()).toContain('In 8 days');
  });

  // Two dates with the same label and day on one contact are supported.
  it('leaves no row behind when a list with twin dates is replaced', async () => {
    const twin = { contact_id: 'c2', name: 'Twin', label: 'Party', is_birthday: false };
    const other = date({ contact_id: 'c3', name: 'Other' });
    const wrapper = mount(UpcomingDatesCard, { props: { days: 30, dates: [date(twin), date(twin), other] } });
    const names = () => wrapper.findAll('li').map(li => li.get('span span').text());
    expect(names()).toEqual(['Twin', 'Twin', 'Other']);

    await wrapper.setProps({ dates: [other, date(twin)] });
    expect(names()).toEqual(['Other', 'Twin']);
    await wrapper.setProps({ dates: [other] });
    expect(names()).toEqual(['Other']);
  });

  it('shows an empty state when nothing is upcoming', () => {
    const wrapper = mount(UpcomingDatesCard, { props: { days: 30, dates: [] } });
    expect(wrapper.text()).toContain('No birthdays or dates in the next 30 days');
    expect(wrapper.findAll('li')).toHaveLength(0);
  });

  it('says when the dates could not be loaded', () => {
    const wrapper = mount(UpcomingDatesCard, { props: { days: 30, dates: [], failed: true } });
    expect(wrapper.text()).toContain('Could not load upcoming dates');
    expect(wrapper.text()).not.toContain('No birthdays');
  });

  it('emits the selected date', async () => {
    const d = date({});
    const wrapper = mount(UpcomingDatesCard, { props: { days: 30, dates: [d] } });
    await wrapper.get('li button').trigger('click');
    expect(wrapper.emitted('select')?.[0]).toEqual([d]);
  });
});
