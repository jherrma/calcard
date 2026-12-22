// @vitest-environment nuxt
import { afterEach, describe, it, expect } from 'vitest';
import { enableAutoUnmount, type DOMWrapper } from '@vue/test-utils';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import ContactForm from './ContactForm.vue';
import { chooseOption, clickButton, clickSubmit, mountForm } from '~/test/support/forms';
import type { AddressBook, Contact, ContactDate, ContactFormData } from '~/types/contacts';

// SCOPE (#274): the dates beside the birthday. `dates` replaces every date of
// the contact, so the form sends it only when one changed, and then with the
// dates it did not touch exactly as the server listed them.

mockNuxtImport('useAuthedImage', () => () => ({ value: null }));

const birthday: ContactDate = { label: 'Birthday', date: '--05-01', kind: 'birthday', yearly: true, reminder: 'none' };
const anniversary: ContactDate = { label: 'Anniversary', date: '2010-06-01', kind: 'anniversary', yearly: true, reminder: null };
const trip: ContactDate = { label: 'Trip', date: '2015-08-09', kind: 'other', yearly: false, reminder: 'same_day_0600' };
/** What a phone may store and the form would refuse as new. */
const labelledBirthday: ContactDate = { label: 'birthday', date: '--02-29', kind: 'other', yearly: true, reminder: null };

function mountDates(dates?: ContactDate[]) {
  const addressBooks = [{ ID: 1, UUID: 'ab-1', Name: 'Personal' } as unknown as AddressBook];
  const contact = dates && {
    id: 'c-1', addressbook_id: '1', uid: 'u', formatted_name: 'John', given_name: 'John',
    dates, created_at: '', updated_at: '',
  } as Contact;
  const wrapper = mountForm(ContactForm, { props: { addressBooks, contact } });
  const rows = () => wrapper.findAll('[data-test="contact-date-row"]');
  const input = (row: DOMWrapper<Element>, name: string) => row.get<HTMLInputElement>(`input[aria-label="${name}"]`);
  const pick = (row: DOMWrapper<Element>, name: string, option: string) =>
    chooseOption(wrapper, row.get(`[role="combobox"][aria-label="${name}"]`) as DOMWrapper<Element>, option);
  const add = async (label: string, day: string, month?: string, year = '') => {
    await clickButton(wrapper, 'Add Date');
    const row = rows().at(-1)!;
    await input(row, 'Label').setValue(label);
    await input(row, 'Day').setValue(day);
    if (month) await pick(row, 'Month', month);
    await input(row, 'Year (optional)').setValue(year);
    return row;
  };
  const submit = async () => {
    await clickSubmit(wrapper);
    return wrapper.emitted('submit')?.at(-1)?.[0] as ContactFormData | undefined;
  };
  return { wrapper, rows, input, pick, add, submit };
}

enableAutoUnmount(afterEach);

describe('ContactForm dates', () => {
  it('shows every date but the birthday, and sends no dates when only the name was edited', async () => {
    const { wrapper, rows, input, submit } = mountDates([birthday, anniversary, trip, labelledBirthday]);
    expect(rows().map(r => ['Label', 'Day', 'Year (optional)'].map(n => input(r, n).element.value))).toEqual([
      ['Anniversary', '1', '2010'], ['Trip', '9', '2015'], ['birthday', '29', ''],
    ]);
    await wrapper.get('input[placeholder="First name"]').setValue('Jack');
    const data = await submit();
    expect(data?.given_name).toBe('Jack');
    expect(data).not.toHaveProperty('dates');
  });

  it('adds dates to a new contact and drops a row left empty', async () => {
    const { wrapper, rows, pick, add, submit } = mountDates();
    await wrapper.get('input[placeholder="First name"]').setValue('John');
    await add(' First met ', '29', 'February');
    await pick(rows()[0]!, 'Reminder', 'No reminder');
    const oneOff = await add('Graduation', '3', 'July', '2027');
    await oneOff.get('input[type="checkbox"]').setValue(false);
    await clickButton(wrapper, 'Add Date');
    expect((await submit())?.dates).toEqual([
      { label: 'First met', date: '--02-29', kind: 'other', yearly: true, reminder: 'none' },
      { label: 'Graduation', date: '2027-07-03', kind: 'other', yearly: false, reminder: null },
    ]);
  });

  it('sends the kind of the new label when dates are relabelled, and the settings they had', async () => {
    const { rows, input, pick, submit } = mountDates([birthday, anniversary, trip]);
    await input(rows()[0]!, 'Label').setValue('Wedding');
    await input(rows()[1]!, 'Label').setValue('anniversary');
    expect((await submit())?.dates).toEqual([
      birthday,
      { ...anniversary, label: 'Wedding', kind: 'other' },
      { ...trip, label: 'anniversary', kind: 'anniversary' },
    ]);
  });

  it('keeps an edited date labelled "birthday" an ordinary date', async () => {
    const { rows, input, submit } = mountDates([birthday, labelledBirthday]);
    await input(rows()[0]!, 'Day').setValue('28');
    expect((await submit())?.dates).toEqual([birthday, { ...labelledBirthday, date: '--02-28' }]);
  });

  it('removes a date and sends the others as they were read', async () => {
    const { rows, submit } = mountDates([birthday, anniversary, trip]);
    await rows()[0]!.get('button[aria-label="Remove date"]').trigger('click');
    expect((await submit())?.dates).toEqual([birthday, trip]);
  });

  it('leaves the birthday to its own field when both changed', async () => {
    const { wrapper, rows, submit } = mountDates([birthday, anniversary]);
    const field = wrapper.get('input[placeholder="Select date"]');
    await field.trigger('focus');
    await field.setValue('1985-04-12');
    await field.trigger('blur');
    await rows()[0]!.get('button[aria-label="Remove date"]').trigger('click');
    const data = await submit();
    expect(data?.birthday).toBe('1985-04-12');
    expect(data?.dates).toEqual([]);
  });

  it.each([
    ['', '1', 'May', '', 'Enter a label'],
    ['Birthday', '1', 'May', '', 'Use the Birthday field'],
    ['x'.repeat(101), '1', 'May', '', 'at most 100 characters'],
    ['Trip', '1', undefined, '', 'Enter an existing day'],
    ['Trip', '29', 'February', '2023', 'Enter an existing day'],
    ['Trip', '1', 'May', '85', 'Enter an existing day'],
    ['Trip', '1', 'May', '1604', 'Enter an existing day'],
  ])('refuses the date "%s" %s %s %s', async (label, day, month, year, message) => {
    const { wrapper, add, submit } = mountDates([]);
    const row = await add(label, day, month, year);
    expect(await submit()).toBeUndefined();
    expect(row.get('[role="alert"]').text()).toContain(message);
    await row.get('button[aria-label="Remove date"]').trigger('click');
    expect(await submit()).toBeDefined();
    expect(wrapper.find('[role="alert"]').exists()).toBe(false);
  });
});
