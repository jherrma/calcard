// @vitest-environment nuxt
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { flushPromises } from '@vue/test-utils';
import { createTestingPinia } from '@pinia/testing';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import BirthdayCalendarBooks from './BirthdayCalendarBooks.vue';
import { useContactsStore } from '~/stores/contacts';
import { field, mountForm } from '~/test/support/forms';

// SCOPE: the reader-side "show in birthday calendar" switches (#254): one per
// book shared with the user, none for their own, a PUT per change.

const { toastSpies } = vi.hoisted(() => ({
  toastSpies: { success: vi.fn(), error: vi.fn(), warn: vi.fn(), info: vi.fn() },
}));
mockNuxtImport('useAppToast', () => () => toastSpies);

const { apiMock } = vi.hoisted(() => ({ apiMock: vi.fn() }));
mockNuxtImport('useApi', () => () => apiMock);

const books = [
  { ID: 1, UUID: 'own', Name: 'Mine', shared: false, permission: 'owner', show_in_birthday_calendar: true },
  { ID: 2, UUID: 'theirs', Name: 'Family', shared: true, permission: 'read', show_in_birthday_calendar: true,
    owner: { id: 'u', display_name: 'Bob' } },
];

beforeEach(() => {
  vi.clearAllMocks();
  apiMock.mockReset();
  apiMock.mockImplementation((url: string, opts?: { body?: Record<string, unknown> }) =>
    Promise.resolve(url === '/api/v1/addressbooks' ? { addressbooks: books.map(b => ({ ...b })) } : { ...opts?.body }));
});

async function mountBooks() {
  const wrapper = mountForm(BirthdayCalendarBooks, { global: { plugins: [createTestingPinia({ stubActions: false })] } });
  await flushPromises();
  const checked = () => (field(wrapper, 'bday-book-theirs').element as HTMLInputElement).checked;
  /** Flips the rendered switch the way a click does (a change of its checkbox). */
  const flip = async () => {
    await field(wrapper, 'bday-book-theirs').setValue(!checked());
    await flushPromises();
  };
  const stored = () => useContactsStore().addressBooks.find(b => b.UUID === 'theirs')?.show_in_birthday_calendar;
  return { wrapper, checked, flip, stored };
}

describe('BirthdayCalendarBooks (#254)', () => {
  it('offers a switch per shared book and sends each change', async () => {
    const { wrapper, checked, flip, stored } = await mountBooks();

    expect(wrapper.text()).toContain('Family');
    expect(wrapper.text()).toContain('shared by Bob');
    expect(wrapper.text()).not.toContain('Mine');
    expect(wrapper.findAll('input[type="checkbox"]')).toHaveLength(1);
    expect(checked()).toBe(true);

    await flip();
    expect(apiMock).toHaveBeenLastCalledWith('/api/v1/addressbooks/theirs/birthday-calendar', {
      method: 'PUT',
      body: { show_in_birthday_calendar: false },
    });
    expect(stored()).toBe(false);
    expect(checked()).toBe(false);
    expect(toastSpies.success).toHaveBeenLastCalledWith('Birthdays from "Family" are hidden');

    await flip();
    expect(apiMock).toHaveBeenLastCalledWith('/api/v1/addressbooks/theirs/birthday-calendar', {
      method: 'PUT',
      body: { show_in_birthday_calendar: true },
    });
    expect(checked()).toBe(true);
    expect(toastSpies.success).toHaveBeenLastCalledWith('Birthdays from "Family" are shown');
    wrapper.unmount();
  });

  it('keeps the stored setting and says why when the change is refused', async () => {
    const { wrapper, checked, flip, stored } = await mountBooks();
    apiMock.mockRejectedValue(Object.assign(new Error('404'), { data: { error: 'Address book not found' } }));

    // Twice: the switch goes back after every refusal, not only the first.
    for (let i = 0; i < 2; i++) {
      await flip();
      expect(apiMock).toHaveBeenLastCalledWith('/api/v1/addressbooks/theirs/birthday-calendar', {
        method: 'PUT',
        body: { show_in_birthday_calendar: false },
      });
      expect(stored()).toBe(true);
      expect(checked()).toBe(true);
    }
    expect(toastSpies.error).toHaveBeenCalledWith('Address book not found');
    expect(toastSpies.success).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it('renders nothing without a shared book', async () => {
    apiMock.mockImplementation(() => Promise.resolve({ addressbooks: [books[0]] }));
    const { wrapper } = await mountBooks();
    expect(wrapper.text()).toBe('');
    wrapper.unmount();
  });
});
