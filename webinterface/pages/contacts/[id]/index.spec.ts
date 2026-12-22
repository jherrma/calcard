// @vitest-environment nuxt
import { afterEach, describe, expect, it, vi } from 'vitest';
import { enableAutoUnmount, flushPromises } from '@vue/test-utils';
import { createTestingPinia } from '@pinia/testing';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import ContactPage from './index.vue';
import { mountForm } from '~/test/support/forms';
import type { ContactDate } from '~/types/contacts';

// SCOPE (#254): the contact page lists every date besides the birthday, told
// apart by `is_birthday` and not by the label, which is shown as written.

const { apiMock } = vi.hoisted(() => ({ apiMock: vi.fn() }));
mockNuxtImport('useApi', () => () => apiMock);
mockNuxtImport('useAuthedImage', () => () => ({ value: null }));
mockNuxtImport('useRoute', () => () => ({ params: { id: 'c-1' }, query: { ab: '4' } }) as never);

enableAutoUnmount(afterEach);

async function showContact(birthday: string | undefined, dates: ContactDate[]) {
  apiMock.mockImplementation((url: string) => Promise.resolve(url === '/api/v1/addressbooks'
    ? { addressbooks: [{ ID: 4, UUID: 'ab-4', Name: 'Personal', shared: false, permission: 'owner' }] }
    : { id: 'c-1', addressbook_id: '4', uid: 'u', formatted_name: 'John Doe', birthday, dates, created_at: '', updated_at: '' }));
  const wrapper = mountForm(ContactPage, { global: { plugins: [createTestingPinia({ stubActions: false })] } });
  await flushPromises();
  expect(apiMock).toHaveBeenCalledWith('/api/v1/addressbooks/ab-4/contacts/c-1');
  /** The lines of the section with that heading, null when it is not shown. */
  const section = (title: string) => wrapper.findAll('section').find((s) => s.find('h5').text() === title)
    ?.findAll('span').map((s) => s.text()) ?? null;
  return section;
}

describe('contact page dates (#254)', () => {
  it('lists the birthday once and the other dates with their labels', async () => {
    const section = await showContact('1994-03-12', [
      { label: 'Birthday', date: '1994-03-12', is_birthday: true },
      { label: 'birthday', date: '1995-04-13', is_birthday: false },
      { label: 'Wedding anniversary', date: '--06-01', is_birthday: false },
    ]);
    expect(section('Birthday')).toEqual(['1994-03-12']);
    expect(section('Dates')).toEqual(['birthday: 1995-04-13', 'Wedding anniversary: --06-01']);
  });

  it('shows no Dates section when the birthday is the only date', async () => {
    const section = await showContact('1994-03-12', [{ label: 'Birthday', date: '1994-03-12', is_birthday: true }]);
    expect(section('Birthday')).toEqual(['1994-03-12']);
    expect(section('Dates')).toBeNull();
  });
});
