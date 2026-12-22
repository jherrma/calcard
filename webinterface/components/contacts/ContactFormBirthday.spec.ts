// @vitest-environment nuxt
import { afterEach, describe, it, expect } from 'vitest';
import { enableAutoUnmount } from '@vue/test-utils';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import ContactForm from './ContactForm.vue';
import { clickSubmit, mountForm } from '~/test/support/forms';
import type { AddressBook, Contact, ContactFormData } from '~/types/contacts';

// SCOPE (#254): the form sends `birthday` only when the user changed the
// field. A birthday without a year (`--0501`, `0000-05-01`) cannot be shown by
// the picker; sending the untouched field ("" or "0-05-01") made the server
// remove or corrupt BDAY, while an absent key leaves it byte for byte.

mockNuxtImport('useAuthedImage', () => () => ({ value: null }));

/** `read` is the birthday as the server reads it into `dates`. */
function mountContact(birthday?: string, read = birthday) {
  const addressBooks = [{ ID: 1, UUID: 'ab-1', Name: 'Personal' } as unknown as AddressBook];
  const contact = {
    id: 'c-1', addressbook_id: '1', uid: 'u', formatted_name: 'John Doe',
    given_name: 'John', family_name: 'Doe', birthday,
    dates: read ? [{ label: 'Birthday', date: read, kind: 'birthday' }] : undefined, created_at: '', updated_at: '',
  } as Contact;
  const wrapper = mountForm(ContactForm, { props: { addressBooks, contact } });
  const input = () => wrapper.get<HTMLInputElement>('input[placeholder="Select date"]');
  /** Types into the date field and leaves it, as a user does. */
  const type = async (text: string) => {
    await input().trigger('focus');
    await input().setValue(text);
    await input().trigger('blur');
  };
  const submit = async (): Promise<ContactFormData> => {
    await clickSubmit(wrapper);
    const events = wrapper.emitted('submit');
    expect(events).toHaveLength(1);
    return events![0]![0] as ContactFormData;
  };
  return { wrapper, input, type, submit };
}

enableAutoUnmount(afterEach);

describe('ContactForm birthday', () => {
  it.each(['--0501', '0000-05-01', '00000501', '1604-05-01'])(
    'shows no date for a birthday without a year (%s) and leaves it out of the payload (#284)',
    async (birthday) => {
      const { input, submit } = mountContact(birthday, '--05-01');
      expect(input().element.value).toBe('');
      await input().trigger('focus');
      await input().trigger('blur');
      expect(await submit()).not.toHaveProperty('birthday');
    },
  );

  it('shows a birthday with a year', () => {
    expect(mountContact('19900501', '1990-05-01').input().element.value).toBe('1990-05-01');
  });

  it.each(['1990-05-01', undefined])(
    'leaves an untouched birthday (%s) out of the payload, also when the field was only visited',
    async (birthday) => {
      const { input, submit } = mountContact(birthday);
      await input().trigger('focus');
      await input().trigger('blur');
      expect(await submit()).not.toHaveProperty('birthday');
    },
  );

  it.each(['--0501', '1990-05-01', undefined])('sends the birthday typed over %s', async (stored) => {
    const { type, submit } = mountContact(stored);
    await type('1985-04-12');
    expect((await submit()).birthday).toBe('1985-04-12');
  });

  it('sends "" when the user clears a birthday the picker showed', async () => {
    const { type, submit } = mountContact('1990-05-01');
    await type('');
    expect((await submit()).birthday).toBe('');
  });
});
