// @vitest-environment nuxt
import { describe, it, expect } from 'vitest';
import { flushPromises } from '@vue/test-utils';
import { createTestingPinia } from '@pinia/testing';
import EventDetailDialog from './EventDetailDialog.vue';
import { clickButton, mountForm } from '~/test/support/forms';
import type { CalendarEvent } from '~/types/calendar';

// SCOPE (#254): Edit and Delete are offered only for an event the user may
// change; the server refuses both in a read-only calendar.

const event: CalendarEvent = {
  id: 'ev-1', calendar_id: 7, uid: 'uid-1', summary: 'Jane (32 years)',
  start: '2026-07-31T00:00:00Z', end: '2026-08-01T00:00:00Z', all_day: true, is_recurring: false,
};

async function mountDialog(editable: boolean, overrides: Partial<CalendarEvent> = {}) {
  const wrapper = mountForm(EventDetailDialog, {
    props: { visible: true, event: overrides.end ? { ...event, ...overrides } : event, editable },
    global: { plugins: [createTestingPinia()] },
  });
  await flushPromises(); // PrimeVue's Dialog renders its content after mounting
  return wrapper;
}

describe('EventDetailDialog', () => {
  it('offers Edit and Delete for an editable event', async () => {
    const wrapper = await mountDialog(true);
    expect(wrapper.text()).toContain('Delete');
    await clickButton(wrapper, 'Edit');
    expect(wrapper.emitted('edit')).toEqual([[event]]);
    wrapper.unmount();
  });

  it('shows a read-only event without Edit and Delete', async () => {
    const wrapper = await mountDialog(false);
    expect(wrapper.text()).toContain('Jane (32 years)');
    expect(wrapper.text()).not.toContain('Edit');
    expect(wrapper.text()).not.toContain('Delete');
    wrapper.unmount();
  });

  // The API's end is the day after the last one (#315).
  it.each([
    ['2026-08-01T00:00:00', undefined],
    ['2026-08-03T00:00:00', new Date(2026, 7, 2)],
  ])('shows the last day of an all-day event that ends (exclusive) at %s', async (end, last) => {
    const wrapper = await mountDialog(true, { start: '2026-07-31T00:00:00', end });
    const day = last?.toLocaleDateString(undefined, { weekday: 'long', year: 'numeric', month: 'long', day: 'numeric' });
    if (day) expect(wrapper.text()).toContain(`to ${day}`);
    else expect(wrapper.text()).not.toMatch(/\bto\b/);
    wrapper.unmount();
  });
});
