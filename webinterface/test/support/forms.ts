// DOM-driven form helpers (#277, finding 2). A form spec that sets `vm.form.*`
// and calls the submit handler itself passes with the template's
// `@submit.prevent` or `v-model` removed. These helpers drive the rendered
// template instead: they type into the real inputs (PrimeVue components are
// rendered, not stubbed) and submit with a click on the form's submit button,
// so the test fails if the submit wiring or the v-model of a field it drives
// is lost. A field the test never touches stays unproven.
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils';
import PrimeVue from 'primevue/config';
import ToastService from 'primevue/toastservice';
import ConfirmationService from 'primevue/confirmationservice';

interface FormMountOptions {
  props?: Record<string, unknown>;
  global?: { plugins?: unknown[]; stubs?: Record<string, unknown> };
}

/**
 * Mounts a page or form with PrimeVue and its services installed, attached to
 * the document (PrimeVue overlays and focus need it). NuxtLink renders its
 * slot, and teleports render in place, so a Dialog's form is inside the
 * wrapper. Pass extra plugins (a testing pinia) and stubs as usual.
 */
export function mountForm(component: unknown, options: FormMountOptions = {}): VueWrapper {
  const global = options.global ?? {};
  return mount(component as never, {
    attachTo: document.body,
    props: options.props,
    global: {
      plugins: [PrimeVue, ToastService, ConfirmationService, ...(global.plugins ?? [])],
      stubs: { NuxtLink: { template: '<a><slot /></a>' }, teleport: true, ...(global.stubs ?? {}) },
    },
  } as never) as VueWrapper;
}

/** Clicks the button whose visible text is `label` (e.g. the one that opens a dialog). */
export async function clickButton(wrapper: VueWrapper, label: string) {
  const button = wrapper.findAll('button').find((b) => b.text().trim() === label);
  if (!button) throw new Error(`no button "${label}"`);
  await button.trigger('click');
  await flushPromises();
}

/**
 * The editable element for an id: the element itself when it is an input,
 * else the input inside it (PrimeVue's Password puts the id on its wrapper).
 */
export function field(wrapper: VueWrapper, id: string) {
  const el = wrapper.find(`[id="${id}"]`);
  if (!el.exists()) throw new Error(`no element with id "${id}"`);
  if (['INPUT', 'TEXTAREA', 'SELECT'].includes(el.element.tagName)) return el;
  const inner = el.find('input, textarea, select');
  if (!inner.exists()) throw new Error(`no input inside "#${id}"`);
  return inner;
}

/** Types a value into the field with that id (an `input` event, as a user would). */
export async function typeInto(wrapper: VueWrapper, id: string, value: string) {
  await field(wrapper, id).setValue(value);
}

/**
 * Submits the form the way a user does: a click on its submit button, which
 * the browser (and happy-dom) turns into a `submit` event on the form. Pass a
 * selector to pick one form on a page that has several.
 */
export async function clickSubmit(wrapper: VueWrapper, formSelector = 'form') {
  const form = wrapper.find(formSelector);
  if (!form.exists()) throw new Error(`no form "${formSelector}"`);
  const button = form.find('button[type="submit"]');
  if (!button.exists()) throw new Error(`no submit button in "${formSelector}"`);
  await button.trigger('click');
  await flushPromises();
}

/**
 * Picks an option of a PrimeVue `Select` the way a user does: a click opens
 * its overlay (rendered in place, see `mountForm`), then a click on the option
 * whose text is `label` (PrimeVue selects on `mousedown`). `select` is the Select's root (`.p-select`) or an
 * element inside it, or the id the Select was given (`inputId` or `id`).
 */
export async function chooseOption(wrapper: VueWrapper, select: string | DOMWrapper<Element>, label: string) {
  let root: DOMWrapper<Element>;
  if (typeof select === 'string') {
    const el = wrapper.find(`[id="${select}"]`);
    if (!el.exists()) throw new Error(`no element with id "${select}"`);
    root = el;
  } else {
    root = select;
  }
  const holder = root.element.closest('.p-select');
  if (!holder) throw new Error('not inside a PrimeVue Select');
  await new DOMWrapper(holder).trigger('click');
  await flushPromises();
  const option = wrapper.findAll('[role="option"]').find((o) => o.text().trim() === label);
  if (!option) {
    const offered = wrapper.findAll('[role="option"]').map((o) => o.text().trim());
    throw new Error(`no option "${label}" (offered: ${offered.join(', ')})`);
  }
  await option.trigger('mousedown');
  await flushPromises();
}
