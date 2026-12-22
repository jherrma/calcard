// @vitest-environment nuxt
import { afterEach, describe, it, expect } from 'vitest';
import { enableAutoUnmount } from '@vue/test-utils';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import ContactForm from './ContactForm.vue';
import { chooseOption, clickSubmit, mountForm } from '~/test/support/forms';
import type { AddressBook, Contact, ContactDate, ContactFormData } from '~/types/contacts';

// SCOPE (#254, #309): the Birthday field shows, changes and removes a birthday
// with or without a year. It is sent in `dates`, only when it changed, so an
// unrelated save leaves BDAY byte for byte.

mockNuxtImport('useAuthedImage', () => () => ({ value: null }));

const trip: ContactDate = { label: 'Trip', date: '2015-08-09', kind: 'other', yearly: false, reminder: null };
const bday = (date: string): ContactDate => ({ label: 'Birthday', date, kind: 'birthday', yearly: true, reminder: 'none' });

/** `raw` is the stored BDAY, `dates` what the server read from the vCard. */
function mountContact(raw?: string, dates: ContactDate[] = []) {
  const addressBooks = [{ ID: 1, UUID: 'ab-1', Name: 'Personal' } as unknown as AddressBook];
  const contact = {
    id: 'c-1', addressbook_id: '1', uid: 'u', formatted_name: 'John Doe',
    given_name: 'John', family_name: 'Doe', birthday: raw, dates, created_at: '', updated_at: '',
  } as Contact;
  const wrapper = mountForm(ContactForm, { props: { addressBooks, contact } });
  const group = wrapper.get('[data-test="contact-birthday"]');
  const input = (name: string) => group.get<HTMLInputElement>(`input[aria-label="${name}"]`);
  const month = () => group.find('[role="combobox"][aria-label="Month"]');
  const shown = () => [input('Day').element.value, month().text(), input('Year (optional)').element.value];
  const enter = async (day: string, monthName: string, year: string) => {
    await input('Day').setValue(day);
    await chooseOption(wrapper, month(), monthName);
    await input('Year (optional)').setValue(year);
  };
  const removeButton = () => group.find('button[aria-label="Remove birthday"]');
  const submit = async () => {
    await clickSubmit(wrapper);
    return wrapper.emitted('submit')?.at(-1)?.[0] as ContactFormData | undefined;
  };
  return { wrapper, group, input, shown, enter, removeButton, submit };
}

enableAutoUnmount(afterEach);

describe('ContactForm birthday', () => {
  it.each([
    ['--0501', '--05-01', ''],
    ['0000-05-01', '--05-01', ''],
    ['1604-05-01', '--05-01', ''],
    ['19900501', '1990-05-01', '1990'],
  ])('shows the birthday %s and does not send it with another change', async (raw, read, year) => {
    const { wrapper, shown, submit } = mountContact(raw, [bday(read), trip]);
    expect(shown()).toEqual(['1', 'May', year]);
    await wrapper.get('input[placeholder="First name"]').setValue('Jack');
    const data = await submit();
    expect(data?.given_name).toBe('Jack');
    expect(data).not.toHaveProperty('dates');
    expect(data).not.toHaveProperty('birthday');
  });

  it.each(['--05-01', '1990-05-01'])('removes the birthday %s and keeps the other dates', async (read) => {
    const { shown, removeButton, submit } = mountContact(read, [bday(read), trip]);
    await removeButton().trigger('click');
    expect(shown()).toEqual(['', 'Month', '']);
    expect(removeButton().exists()).toBe(false);
    expect((await submit())?.dates).toEqual([trip]);
  });

  it.each([
    ['--05-01', '1985', '1985-04-12'],
    ['1990-05-01', '', '--04-12'],
  ])('changes %s and keeps its reminder', async (read, year, date) => {
    const { enter, submit } = mountContact(read, [bday(read), trip]);
    await enter('12', 'April', year);
    expect((await submit())?.dates).toEqual([{ ...bday(date) }, trip]);
  });

  it('adds a birthday', async () => {
    const { enter, removeButton, submit } = mountContact();
    expect(removeButton().exists()).toBe(false);
    await enter('29', 'February', '');
    expect((await submit())?.dates).toEqual([{ ...bday('--02-29'), reminder: null }]);
  });

  it('leaves a birthday the server cannot read alone', async () => {
    const { shown, submit } = mountContact('circa 1800');
    expect(shown()).toEqual(['', 'Month', '']);
    expect(await submit()).not.toHaveProperty('dates');
  });

  it('refuses a day that does not exist until it is corrected', async () => {
    const { group, input, submit } = mountContact('--0501', [bday('--05-01')]);
    await input('Day').setValue('32');
    expect(await submit()).toBeUndefined();
    expect(group.get('[role="alert"]').text()).toContain('Enter an existing day');
    await input('Day').setValue('1');
    expect(await submit()).not.toHaveProperty('dates');
    expect(group.find('[role="alert"]').exists()).toBe(false);
  });
});
