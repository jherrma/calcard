// @vitest-environment nuxt
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { DOMWrapper, mount } from '@vue/test-utils';
import { nextTick } from 'vue';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import ContactForm from './ContactForm.vue';
import { chooseOption, clickButton, clickSubmit, mountForm as mountRendered } from '~/test/support/forms';
import type { AddressBook } from '~/types/contacts';

// SCOPE: the object-URL leak fixed in #25. ContactForm used to build the photo
// preview via URL.createObjectURL(...) INSIDE a computed, so every recompute
// allocated a fresh blob: URL and the previous one was never revoked — leaking
// for the tab's lifetime. The fix allocates the URL explicitly on file select,
// revokes the previous one before replacing it, and revokes on unmount. These
// tests assert create-count === revoke-count (nothing leaks) and that a remote
// https photo URL (owned by useAuthedImage, not us) is never revoked. They FAIL
// on the pre-fix code, where revokeObjectURL is never called.

// Mock the authed-image composable so we can inject an existing (remote) photo
// URL without any network / useApi dependency. hoisted so it is safe to
// reference from the (hoisted) mockNuxtImport factory.
const { authedImageRef, useAuthedImageMock } = vi.hoisted(() => {
  const authedImageRef: { value: string | null } = { value: null };
  return { authedImageRef, useAuthedImageMock: (_url?: unknown) => authedImageRef };
});

mockNuxtImport('useAuthedImage', () => useAuthedImageMock);

interface FormVm {
  photoPreview: string | null;
  onFileSelected: (event: Event) => void;
  removePhoto: () => void;
}

let createCount = 0;
let createObjectURL: ReturnType<typeof vi.fn>;
let revokeObjectURL: ReturnType<typeof vi.fn>;

// A file selection event shaped just enough for onFileSelected (reads
// event.target.files?.[0]). The file object itself only needs to be truthy —
// URL.createObjectURL is stubbed and ignores it.
function fileEvent(name: string): Event {
  const file = { name, type: 'image/png' } as unknown as File;
  return { target: { files: [file] } } as unknown as Event;
}

function mountForm() {
  const addressBooks = [
    { ID: 1, UUID: 'ab-1', Name: 'Personal' } as unknown as AddressBook,
  ];
  const wrapper = mount(ContactForm, {
    props: { addressBooks },
    shallow: true,
  });
  return { wrapper, vm: wrapper.vm as unknown as FormVm };
}

beforeEach(() => {
  createCount = 0;
  createObjectURL = vi.fn(() => `blob:mock-${++createCount}`);
  revokeObjectURL = vi.fn();
  authedImageRef.value = null;
  // Augment the real URL constructor so `new URL()` elsewhere still works.
  vi.stubGlobal('URL', Object.assign(globalThis.URL, { createObjectURL, revokeObjectURL }));
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('ContactForm photo preview object-URL lifecycle', () => {
  it('revokes the previous object URL on replacement and on unmount (no leak)', async () => {
    const { wrapper, vm } = mountForm();

    // First selection allocates one blob URL, revokes nothing.
    vm.onFileSelected(fileEvent('a.png'));
    await nextTick();
    expect(createObjectURL).toHaveBeenCalledTimes(1);
    expect(revokeObjectURL).toHaveBeenCalledTimes(0);
    expect(vm.photoPreview).toBe('blob:mock-1');

    // Selecting another photo must revoke the previous URL before allocating.
    vm.onFileSelected(fileEvent('b.png'));
    await nextTick();
    expect(createObjectURL).toHaveBeenCalledTimes(2);
    expect(revokeObjectURL).toHaveBeenCalledTimes(1);
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:mock-1');
    expect(vm.photoPreview).toBe('blob:mock-2');

    // Unmount revokes the currently-held URL.
    wrapper.unmount();
    expect(revokeObjectURL).toHaveBeenCalledTimes(2);
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:mock-2');

    // Every allocated URL was revoked exactly once — nothing leaked.
    expect(revokeObjectURL.mock.calls.length).toBe(createObjectURL.mock.calls.length);
  });

  it('revokes the object URL when the photo is removed', async () => {
    const { vm } = mountForm();

    vm.onFileSelected(fileEvent('a.png'));
    await nextTick();
    expect(createObjectURL).toHaveBeenCalledTimes(1);

    vm.removePhoto();
    await nextTick();
    expect(revokeObjectURL).toHaveBeenCalledTimes(1);
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:mock-1');
    expect(vm.photoPreview).toBeNull();
  });

  it('never revokes a remote https photo URL it did not allocate', async () => {
    authedImageRef.value = 'https://cdn.example.com/photo.jpg';
    const { wrapper, vm } = mountForm();

    // With no local file selected the preview is the remote URL, untouched.
    expect(vm.photoPreview).toBe('https://cdn.example.com/photo.jpg');

    // Drive the full allocate -> replace -> unmount lifecycle.
    vm.onFileSelected(fileEvent('a.png'));
    await nextTick();
    vm.onFileSelected(fileEvent('b.png'));
    await nextTick();
    wrapper.unmount();

    const revokedArgs = revokeObjectURL.mock.calls.map((c) => c[0]);
    // The remote URL is never passed to revoke...
    expect(revokedArgs).not.toContain('https://cdn.example.com/photo.jpg');
    // ...and everything we did revoke is a blob: URL we allocated.
    for (const arg of revokedArgs) {
      expect(String(arg).startsWith('blob:')).toBe(true);
    }
  });
});

// Through the rendered template (#277, finding 2): what is typed into the
// fields is what the form emits on Create.
describe('ContactForm submit (DOM)', () => {
  const addressBooks = [{ ID: 1, UUID: 'ab-1', Name: 'Personal' } as unknown as AddressBook];
  const typeByPlaceholder = async (wrapper: ReturnType<typeof mountRendered>, placeholder: string, value: string) => {
    const input = wrapper.find(`[placeholder="${placeholder}"]`);
    expect(input.exists(), placeholder).toBe(true);
    await input.setValue(value);
  };

  it('emits the typed contact when Create is clicked', async () => {
    const wrapper = mountRendered(ContactForm, { props: { addressBooks } });
    await typeByPlaceholder(wrapper, 'First name', ' Ada ');
    await typeByPlaceholder(wrapper, 'Last name', 'Lovelace');
    await typeByPlaceholder(wrapper, 'Company or organization', 'Analytical Engines');
    await clickButton(wrapper, 'Add Email');
    await typeByPlaceholder(wrapper, 'email@example.com', 'ada@example.test');
    await typeByPlaceholder(wrapper, 'Add notes...', 'Met at the lecture');

    await clickSubmit(wrapper);

    const emitted = wrapper.emitted('submit');
    expect(emitted).toHaveLength(1);
    expect(emitted![0]![0]).toMatchObject({
      given_name: 'Ada',
      family_name: 'Lovelace',
      organization: 'Analytical Engines',
      emails: [expect.objectContaining({ value: 'ada@example.test' })],
      notes: 'Met at the lecture',
    });
    wrapper.unmount();
  });

  it('emits the name parts, a phone, an address and a link with the types picked', async () => {
    const wrapper = mountRendered(ContactForm, { props: { addressBooks } });
    await typeByPlaceholder(wrapper, 'Mr., Dr.', 'Dr.');
    await typeByPlaceholder(wrapper, 'First name', 'Ada');
    await typeByPlaceholder(wrapper, 'Middle name', 'Augusta');
    await typeByPlaceholder(wrapper, 'Last name', 'Lovelace');
    await typeByPlaceholder(wrapper, 'Jr., III', 'II');
    await typeByPlaceholder(wrapper, 'Nickname', 'Countess');
    await typeByPlaceholder(wrapper, 'Job title', 'Analyst');

    await clickButton(wrapper, 'Add Phone');
    const phone = wrapper.find('[placeholder="+1 (555) 000-0000"]');
    await chooseOption(wrapper, new DOMWrapper(phone.element.parentElement!).find('.p-select'), 'work');
    await phone.setValue('+44 20 7946 0000');

    await clickButton(wrapper, 'Add Address');
    const street = wrapper.find('[placeholder="Street"]');
    await chooseOption(wrapper, new DOMWrapper(street.element.parentElement!).find('.p-select'), 'work');
    await street.setValue('12 St James Square');
    await typeByPlaceholder(wrapper, 'City', 'London');
    await typeByPlaceholder(wrapper, 'State / Province', 'Westminster');
    await typeByPlaceholder(wrapper, 'Postal Code', 'SW1Y 4JH');
    await typeByPlaceholder(wrapper, 'Country', 'United Kingdom');

    await clickButton(wrapper, 'Add Link');
    const link = wrapper.find('[placeholder="https://example.com"]');
    await chooseOption(wrapper, new DOMWrapper(link.element.parentElement!).find('.p-select'), 'blog');
    await link.setValue('https://ada.example.test');

    await clickSubmit(wrapper);

    expect(wrapper.emitted('submit')![0]![0]).toMatchObject({
      prefix: 'Dr.',
      given_name: 'Ada',
      middle_name: 'Augusta',
      family_name: 'Lovelace',
      suffix: 'II',
      nickname: 'Countess',
      title: 'Analyst',
      phones: [{ type: 'work', value: '+44 20 7946 0000', primary: false }],
      addresses: [{
        type: 'work', street: '12 St James Square', city: 'London', state: 'Westminster',
        postal_code: 'SW1Y 4JH', country: 'United Kingdom',
      }],
      urls: [{ type: 'blog', value: 'https://ada.example.test' }],
    });
    wrapper.unmount();
  });

  it('keeps the address book picked in the select for the parent to read', async () => {
    const books = [...addressBooks, { ID: 2, UUID: 'ab-2', Name: 'Work' } as unknown as AddressBook];
    const wrapper = mountRendered(ContactForm, { props: { addressBooks: books } });
    await typeByPlaceholder(wrapper, 'First name', 'Ada');
    // The parent reads the exposed selectedAddressBookId when the form submits.
    await chooseOption(wrapper, wrapper.find('.p-select'), 'Work');

    await clickSubmit(wrapper);

    expect(wrapper.emitted('submit')).toHaveLength(1);
    expect((wrapper.vm as unknown as { selectedAddressBookId: number }).selectedAddressBookId).toBe(2);
    wrapper.unmount();
  });

  it('emits nothing without a name or organization', async () => {
    const wrapper = mountRendered(ContactForm, { props: { addressBooks } });
    await typeByPlaceholder(wrapper, 'Add notes...', 'Only notes');

    await clickSubmit(wrapper);

    expect(wrapper.emitted('submit')).toBeUndefined();
    expect(wrapper.text()).toContain('At least one of first name, last name, or organization is required');
    wrapper.unmount();
  });
});
