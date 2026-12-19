// @vitest-environment nuxt
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { mount, flushPromises } from '@vue/test-utils';
import { createTestingPinia } from '@pinia/testing';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import BirthdayCalendarBooks from './BirthdayCalendarBooks.vue';
import { useContactsStore } from '~/stores/contacts';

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
  apiMock.mockImplementation((url: string) =>
    Promise.resolve(url === '/api/v1/addressbooks' ? { addressbooks: books.map(b => ({ ...b })) } : { show_in_birthday_calendar: false }));
});

describe('BirthdayCalendarBooks (#254)', () => {
  it('offers a switch per shared book and sends the change', async () => {
    const pinia = createTestingPinia({ stubActions: false });
    const wrapper = mount(BirthdayCalendarBooks, { global: { plugins: [pinia] } });
    await flushPromises();

    expect(wrapper.text()).toContain('Family');
    expect(wrapper.text()).toContain('shared by Bob');
    expect(wrapper.text()).not.toContain('Mine');

    const vm = wrapper.vm as unknown as { toggle: (b: unknown, show: boolean) => Promise<void> };
    const store = useContactsStore();
    await vm.toggle(store.addressBooks.find(b => b.UUID === 'theirs'), false);

    expect(apiMock).toHaveBeenCalledWith('/api/v1/addressbooks/theirs/birthday-calendar', {
      method: 'PUT',
      body: { show_in_birthday_calendar: false },
    });
    expect(store.addressBooks.find(b => b.UUID === 'theirs')?.show_in_birthday_calendar).toBe(false);
    expect(toastSpies.success).toHaveBeenCalled();
  });

  it('renders nothing without a shared book', async () => {
    apiMock.mockImplementation(() => Promise.resolve({ addressbooks: [books[0]] }));
    const pinia = createTestingPinia({ stubActions: false });
    const wrapper = mount(BirthdayCalendarBooks, { global: { plugins: [pinia] } });
    await flushPromises();
    expect(wrapper.text()).toBe('');
  });
});
