// @vitest-environment nuxt
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { flushPromises } from '@vue/test-utils';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import { useRouter } from '#imports';
import LoginPage from './login.vue';
import { clickSubmit, mountForm, typeInto } from '~/test/support/forms';

// SCOPE: the login form through its rendered template (#277, finding 2): what
// is typed into the fields is what the store is asked to sign in with, and an
// invalid form sends nothing.

const { apiMock } = vi.hoisted(() => ({ apiMock: vi.fn() }));
mockNuxtImport('useApi', () => () => apiMock);

const { authStoreMock } = vi.hoisted(() => ({ authStoreMock: { login: vi.fn() } }));
mockNuxtImport('useAuthStore', () => () => authStoreMock);

let push: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
  apiMock.mockReset();
  apiMock.mockImplementation((url: string) =>
    Promise.resolve(url.endsWith('/auth/methods')
      ? { methods: [{ type: 'local', name: 'Email' }] }
      : { admin_configured: true, smtp_enabled: false, registration_enabled: true }));
  authStoreMock.login.mockReset();
  authStoreMock.login.mockResolvedValue(undefined);
  push = vi.spyOn(useRouter(), 'push').mockResolvedValue(undefined);
  push.mockClear();
});

describe('login form (DOM)', () => {
  it('signs in with what is typed and opens the dashboard', async () => {
    const wrapper = mountForm(LoginPage);
    await flushPromises();
    await typeInto(wrapper, 'email', 'me@example.test');
    await typeInto(wrapper, 'password', 'my secret');
    await wrapper.find('[id="remember"] input').setValue(true);

    await clickSubmit(wrapper);

    expect(authStoreMock.login).toHaveBeenCalledWith({ email: 'me@example.test', password: 'my secret', remember: true });
    expect(push).toHaveBeenCalledWith('/');
    wrapper.unmount();
  });

  it('sends nothing for an address that is not one', async () => {
    const wrapper = mountForm(LoginPage);
    await flushPromises();
    await typeInto(wrapper, 'email', 'not-an-address');
    await typeInto(wrapper, 'password', 'my secret');

    await clickSubmit(wrapper);

    expect(authStoreMock.login).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it("shows the server's message when the sign-in is refused", async () => {
    authStoreMock.login.mockRejectedValue({ data: { message: 'invalid email or password' } });
    const wrapper = mountForm(LoginPage);
    await flushPromises();
    await typeInto(wrapper, 'email', 'me@example.test');
    await typeInto(wrapper, 'password', 'wrong');

    await clickSubmit(wrapper);

    expect(wrapper.text()).toContain('invalid email or password');
    expect(push).not.toHaveBeenCalled();
    wrapper.unmount();
  });
});
