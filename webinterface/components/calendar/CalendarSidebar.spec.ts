// @vitest-environment nuxt
import { afterEach, describe, expect, it } from 'vitest';
import { enableAutoUnmount, flushPromises } from '@vue/test-utils';
import CalendarSidebar from './CalendarSidebar.vue';
import { mountForm } from '~/test/support/forms';
import type { Calendar } from '~/types/calendar';

// SCOPE (#254): the menu of an owned calendar. The generated Birthdays calendar
// can be edited (name, colour) and published through its public link, but the
// server refuses sharing it with people and deleting it, so neither is offered.

enableAutoUnmount(afterEach);

const calendar = (id: string, extra: Partial<Calendar> = {}) => ({
  id, uuid: `uuid-${id}`, path: `${id}.ics`, name: id, color: '#123456', visible: true,
  created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z', ...extra,
});

/** Opens the menu of the only calendar and returns its entries' texts and a click helper. */
async function openMenu(cal: ReturnType<typeof calendar>) {
  const wrapper = mountForm(CalendarSidebar, { props: { calendars: [cal] } });
  await wrapper.get('.group button').trigger('click');
  await flushPromises();
  const items = () => wrapper.findAll('[role="menuitem"]');
  const click = async (label: string) => {
    const item = items().find((i) => i.text() === label);
    if (!item) throw new Error(`no menu entry "${label}"`);
    await item.get('.p-menu-item-content').trigger('click');
  };
  return { wrapper, labels: items().map((i) => i.text()), click };
}

describe('CalendarSidebar menu (#254)', () => {
  it('offers Edit, Share and Delete for a calendar', async () => {
    const work = calendar('Work');
    const { wrapper, labels, click } = await openMenu(work);

    expect(labels).toEqual(['Edit', 'Share', 'Delete']);
    expect(wrapper.find('.pi-gift').exists()).toBe(false);
    await click('Delete');
    expect(wrapper.emitted('delete-calendar')).toEqual([[work]]);
  });

  it('offers only Edit and the public link for the generated Birthdays calendar', async () => {
    const birthdays = calendar('Birthdays', { generated: true });
    const { wrapper, labels, click } = await openMenu(birthdays);

    expect(labels).toEqual(['Edit', 'Public link']);
    expect(wrapper.find('.pi-gift').attributes('title')).toContain('Read-only');
    await click('Public link');
    expect(wrapper.emitted('share-calendar')).toEqual([[birthdays]]);
    expect(wrapper.emitted('delete-calendar')).toBeUndefined();
  });
});
