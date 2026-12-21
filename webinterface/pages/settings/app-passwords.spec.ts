// @vitest-environment nuxt
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { flushPromises } from '@vue/test-utils';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import AppPasswordsPage from './app-passwords.vue';
import { clickButton, clickSubmit, field, mountForm, typeInto } from '~/test/support/forms';

// SCOPE: the create form of Settings → App Passwords through its rendered
// template (#277, finding 2): the typed name and the ticked scopes are what is
// sent, and the one-time password is shown afterwards.

const { apiMock } = vi.hoisted(() => ({ apiMock: vi.fn() }));
mockNuxtImport('useApi', () => () => apiMock);
const { toastSpies } = vi.hoisted(() => ({
  toastSpies: { success: vi.fn(), error: vi.fn(), warn: vi.fn(), info: vi.fn() },
}));
mockNuxtImport('useAppToast', () => () => toastSpies);

beforeEach(() => {
  vi.clearAllMocks();
  apiMock.mockReset();
  apiMock.mockImplementation((_url: string, opts?: { method?: string }) =>
    Promise.resolve(opts?.method === 'POST'
      ? { id: 'ap-1', name: 'Thunderbird', password: 'the-one-time-secret', scopes: ['caldav'], created_at: '2026-12-01T00:00:00Z',
        credentials: { username: 'abcdefghijklmnop', server_url: 'https://cal.example.test/dav/' } }
      : { app_passwords: [] }));
});

async function openCreateDialog() {
  const wrapper = mountForm(AppPasswordsPage);
  await flushPromises();
  await clickButton(wrapper, 'Create App Password');
  return wrapper;
}

describe('app password create form (DOM)', () => {
  it('creates a password with the typed name and the ticked scopes', async () => {
    const wrapper = await openCreateDialog();
    await typeInto(wrapper, 'ap-name', '  Thunderbird  ');
    await field(wrapper, 'scope-carddav').setValue(false);

    await clickSubmit(wrapper);

    expect(apiMock).toHaveBeenCalledWith('/api/v1/app-passwords', {
      method: 'POST',
      body: { name: 'Thunderbird', scopes: ['caldav'] },
    });
    expect((wrapper.find('input[readonly]').element as HTMLInputElement).value).toBe('the-one-time-secret');
    expect(wrapper.text()).toContain('abcdefghijklmnop');
    wrapper.unmount();
  });

  it('sends nothing without a name or without a scope', async () => {
    const wrapper = await openCreateDialog();
    await clickSubmit(wrapper);
    expect(wrapper.text()).toContain('Name is required');

    await typeInto(wrapper, 'ap-name', 'Phone');
    await field(wrapper, 'scope-caldav').setValue(false);
    await field(wrapper, 'scope-carddav').setValue(false);
    await clickSubmit(wrapper);
    expect(wrapper.text()).toContain('At least one scope is required');

    expect(apiMock).not.toHaveBeenCalledWith('/api/v1/app-passwords', expect.objectContaining({ method: 'POST' }));
    wrapper.unmount();
  });
});
