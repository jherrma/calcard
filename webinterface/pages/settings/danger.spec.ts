// @vitest-environment nuxt
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { flushPromises } from '@vue/test-utils';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import DangerPage from './danger.vue';
import { clickSubmit, mountForm, typeInto } from '~/test/support/forms';

// SCOPE: the account-deletion form through its rendered template (#277,
// finding 2): it sends the typed password and confirmation, only once the
// confirmation reads DELETE, and then signs the user out.

const { apiMock } = vi.hoisted(() => ({ apiMock: vi.fn() }));
mockNuxtImport('useApi', () => () => apiMock);
const { toastSpies } = vi.hoisted(() => ({
  toastSpies: { success: vi.fn(), error: vi.fn(), warn: vi.fn(), info: vi.fn() },
}));
mockNuxtImport('useAppToast', () => () => toastSpies);
const { authStoreMock } = vi.hoisted(() => ({ authStoreMock: { clearAuth: vi.fn() } }));
mockNuxtImport('useAuthStore', () => () => authStoreMock);
const { navigateToMock } = vi.hoisted(() => ({ navigateToMock: vi.fn() }));
mockNuxtImport('navigateTo', () => navigateToMock);

beforeEach(() => {
  vi.clearAllMocks();
  apiMock.mockReset();
  apiMock.mockResolvedValue(undefined);
});

describe('delete-account form (DOM)', () => {
  it('deletes the account with the typed password and signs out', async () => {
    const wrapper = mountForm(DangerPage);
    await flushPromises();
    await typeInto(wrapper, 'delete-password', 'my password');
    await typeInto(wrapper, 'delete-confirm', 'DELETE');

    await clickSubmit(wrapper);

    expect(apiMock).toHaveBeenCalledWith('/api/v1/users/me', {
      method: 'DELETE',
      body: { password: 'my password', confirmation: 'DELETE' },
    });
    expect(authStoreMock.clearAuth).toHaveBeenCalled();
    expect(navigateToMock).toHaveBeenCalledWith('/auth/login');
    wrapper.unmount();
  });

  it('sends nothing until the confirmation reads DELETE', async () => {
    const wrapper = mountForm(DangerPage);
    await flushPromises();
    await typeInto(wrapper, 'delete-password', 'my password');
    await typeInto(wrapper, 'delete-confirm', 'delete');

    await wrapper.find('form').trigger('submit');
    await flushPromises();

    expect(apiMock).not.toHaveBeenCalled();
    expect(authStoreMock.clearAuth).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it("keeps the user signed in and shows the server's message when deletion fails", async () => {
    apiMock.mockRejectedValue({ data: { message: 'invalid password' } });
    const wrapper = mountForm(DangerPage);
    await flushPromises();
    await typeInto(wrapper, 'delete-password', 'wrong');
    await typeInto(wrapper, 'delete-confirm', 'DELETE');

    await clickSubmit(wrapper);

    expect(wrapper.text()).toContain('invalid password');
    expect(authStoreMock.clearAuth).not.toHaveBeenCalled();
    wrapper.unmount();
  });
});
