// @vitest-environment nuxt
import { describe, it, expect } from 'vitest';
import { mount } from '@vue/test-utils';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import ContactForm from './ContactForm.vue';
import type { AddressBook, Contact, ContactFormData } from '~/types/contacts';

// SCOPE (#254): the form sends `birthday` only when the user changed the
// field. A birthday without a year (`--0501`, `0000-05-01`) cannot be shown by
// the picker; sending the untouched field ("" or "0-05-01") made the server
// remove or corrupt BDAY, while an absent key leaves it byte for byte.

mockNuxtImport('useAuthedImage', () => () => ({ value: null }));

interface FormVm {
  birthdayDate: Date | null;
  triggerSubmit: () => void;
}

function mountForm(birthday?: string) {
  const addressBooks = [{ ID: 1, UUID: 'ab-1', Name: 'Personal' } as unknown as AddressBook];
  const contact = {
    id: 'c-1', addressbook_id: '1', uid: 'u', formatted_name: 'John Doe',
    given_name: 'John', family_name: 'Doe', birthday, created_at: '', updated_at: '',
  } as Contact;
  const wrapper = mount(ContactForm, {
    props: { addressBooks, contact },
    shallow: true,
  });
  const vm = wrapper.vm as unknown as FormVm;
  const submit = (): ContactFormData => {
    vm.triggerSubmit();
    const events = wrapper.emitted('submit');
    expect(events).toBeTruthy();
    return events![events!.length - 1]![0] as ContactFormData;
  };
  return { vm, submit };
}

describe('ContactForm birthday', () => {
  it.each(['--0501', '0000-05-01', '1990-05-01', undefined])(
    'leaves an untouched birthday (%s) out of the payload',
    (birthday) => {
      const { submit } = mountForm(birthday);
      expect('birthday' in submit()).toBe(false);
    },
  );

  it('sends a changed birthday', () => {
    const { vm, submit } = mountForm('--0501');
    vm.birthdayDate = new Date(1985, 3, 12);
    expect(submit().birthday).toBe('1985-04-12');
  });

  it('sends "" when the user clears a birthday the picker showed', () => {
    const { vm, submit } = mountForm('1990-05-01');
    vm.birthdayDate = null;
    expect(submit().birthday).toBe('');
  });
});
