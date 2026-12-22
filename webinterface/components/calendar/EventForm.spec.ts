// @vitest-environment nuxt
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { DOMWrapper, mount } from '@vue/test-utils';
import { nextTick } from 'vue';
import { createTestingPinia } from '@pinia/testing';
import type { TestingPinia } from '@pinia/testing';
import PrimeVue from 'primevue/config';
import EventForm from './EventForm.vue';
import { chooseOption, clickSubmit, field, mountForm as mountRendered, typeInto as typeIntoField } from '~/test/support/forms';
import { toRFC3339, useCalendarStore } from '~/stores/calendars';
import {
  usePreferencesStore,
  PREF_DEFAULT_ALL_DAY,
  PREF_DEFAULT_EVENT_DURATION,
  PREF_FIRST_DAY_OF_WEEK,
  PREF_TIME_FORMAT,
} from '~/stores/preferences';
import type { CalendarEvent, EventFormData, RecurrenceRule, Reminder } from '~/types/calendar';
import { offsetReminder } from '~/utils/reminders';

// EventForm is a heavy PrimeVue/Vuelidate-style component. Rather than driving the
// real inputs (brittle), we shallow-mount so all child inputs are stubbed, then
// exercise the extractable recurrence-payload logic in handleSubmit by setting the
// component's own reactive state and inspecting the emitted `submit` payload.

function baseEvent(overrides: Partial<CalendarEvent> = {}): CalendarEvent {
  return {
    id: 'ev-1',
    calendar_id: 1,
    uid: 'uid-1',
    summary: 'Team sync',
    // 11:00-12:00 on the machine's own clock: the tests type local wall-clock
    // text, so a fixed-offset instant made them depend on the zone they ran in
    // (#277, finding 4; CI runs them in UTC, check with TZ=America/Los_Angeles).
    start: new Date(2026, 1, 9, 11, 0).toISOString(),
    end: new Date(2026, 1, 9, 12, 0).toISOString(),
    all_day: false,
    is_recurring: false,
    ...overrides,
  } as CalendarEvent;
}

interface FormVm {
  enableRecurrence: boolean;
  recurrenceEnd: 'never' | 'count' | 'until';
  recurrence: { frequency: string; interval: number; by_day: string[]; count: number };
  recurrenceUntilDate: Date | null;
  form: { summary: string; all_day: boolean; start: Date; end: Date; calendar_id: string };
  hourFormat: string;
  weekDays: { label: string; value: string }[];
  handleSubmit: () => void;
}

let pinia: TestingPinia;

// Seed the writable calendar every mount needs, plus the preference values the
// form reads at setup time.
function seedStores(prefs: Record<string, string> = {}) {
  const store = useCalendarStore();
  store.calendars = [
    { id: 1, uuid: 'u1', path: '/c/1', name: 'Work', color: '#3b82f6', shared: false, created_at: '', updated_at: '' } as never,
  ];
  const preferences = usePreferencesStore();
  preferences.preferences = { ...preferences.preferences, ...prefs };
  return { store, preferences };
}

async function mountForm(event: CalendarEvent) {
  seedStores();
  const wrapper = mount(EventForm, {
    props: { event },
    shallow: true,
    global: { plugins: [pinia] },
  });
  return { wrapper, vm: wrapper.vm as unknown as FormVm };
}

// Create mode: no `event` prop, so the form falls back to the configured defaults.
async function mountCreateForm(
  prefs: Record<string, string> = {},
  props: Record<string, unknown> = {},
) {
  seedStores(prefs);
  const wrapper = mount(EventForm, {
    props,
    shallow: true,
    global: { plugins: [pinia] },
  });
  return { wrapper, vm: wrapper.vm as unknown as FormVm };
}

const MINUTE_MS = 60 * 1000;

function submittedRecurrence(wrapper: ReturnType<typeof mount>): RecurrenceRule | undefined {
  const events = wrapper.emitted('submit');
  expect(events).toBeTruthy();
  const payload = events![0]![0] as EventFormData;
  return payload.recurrence;
}

beforeEach(() => {
  pinia = createTestingPinia({ stubActions: false });
});

// The API's all-day end is the day after the last one; the form shows and takes
// the last day itself (#315).
describe('EventForm all-day range', () => {
  const day = (d: number) => new Date(2026, 1, d);

  it.each([
    ['one day', '2026-02-10T00:00:00', day(9)],
    ['three days', '2026-02-12T00:00:00', day(11)],
    ['no length (stored before #315)', '2026-02-09T00:00:00', day(9)],
  ])('shows the last day of an event of %s and sends the day after', async (_name, end, last) => {
    const { wrapper, vm } = await mountForm(baseEvent({ all_day: true, start: '2026-02-09T00:00:00', end }));
    expect([vm.form.start, vm.form.end]).toEqual([day(9), last]);

    vm.handleSubmit();
    const payload = wrapper.emitted('submit')![0]![0] as EventFormData;
    expect([payload.start, payload.end]).toEqual([day(9), day(last.getDate() + 1)]);
  });

  it('refuses a last day before the start', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({ all_day: true, start: '2026-02-09T00:00:00', end: '2026-02-10T00:00:00' }));
    vm.form.end = day(8);
    vm.handleSubmit();
    expect(wrapper.emitted('submit')).toBeFalsy();
  });

  it('shows the last day of a range selected in the grid', async () => {
    const { vm } = await mountCreateForm({}, { initialStart: day(9), initialEnd: day(12), initialAllDay: true });
    expect([vm.form.start, vm.form.end]).toEqual([day(9), day(11)]);
  });

  it('does not count the day a timed event ends at midnight of', async () => {
    const { vm } = await mountForm(baseEvent({ start: new Date(2026, 1, 9, 22).toISOString(), end: day(10).toISOString() }));
    vm.form.all_day = true;
    await nextTick();
    expect([vm.form.start, vm.form.end]).toEqual([day(9), day(9)]);
  });

  it('sends the days in the browser\'s zone, whatever zone is picked', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({ all_day: true, start: '2026-02-09T00:00:00', end: '2026-02-10T00:00:00' }));
    (vm.form as unknown as { timezone: string }).timezone = 'Pacific/Pago_Pago';
    vm.handleSubmit();
    expect((wrapper.emitted('submit')![0]![0] as EventFormData).timezone)
      .toBe(Intl.DateTimeFormat().resolvedOptions().timeZone);
  });
});

describe('EventForm recurrence payload', () => {
  it('emits count and NOT until when the end condition is "count"', async () => {
    const { wrapper, vm } = await mountForm(baseEvent());
    vm.enableRecurrence = true;
    vm.recurrence.frequency = 'WEEKLY';
    vm.recurrenceEnd = 'count';
    vm.recurrence.count = 5;
    await nextTick();

    vm.handleSubmit();

    const rec = submittedRecurrence(wrapper);
    expect(rec).toMatchObject({ frequency: 'WEEKLY', interval: 1, count: 5 });
    expect(rec).not.toHaveProperty('until'); // mutual exclusivity
  });

  it('emits until and NOT count when the end condition is "until"', async () => {
    const { wrapper, vm } = await mountForm(baseEvent());
    vm.enableRecurrence = true;
    vm.recurrenceEnd = 'until';
    vm.recurrenceUntilDate = new Date(2026, 11, 31, 0, 0, 0); // Dec 31 2026 local
    await nextTick();

    vm.handleSubmit();

    const rec = submittedRecurrence(wrapper);
    expect(rec).toHaveProperty('until');
    expect(rec).not.toHaveProperty('count'); // mutual exclusivity
    // until is serialized offset-preserving (RFC3339), never a bare UTC 'Z'.
    expect(rec!.until).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}$/);
  });

  it('serializes the all-day until boundary as local midnight with offset (not Z)', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({ all_day: true }));
    vm.enableRecurrence = true;
    vm.recurrenceEnd = 'until';
    vm.recurrenceUntilDate = new Date(2026, 11, 31, 0, 0, 0);
    await nextTick();

    vm.handleSubmit();

    const rec = submittedRecurrence(wrapper);
    // Local-midnight boundary preserved verbatim; offset suffix, no 'Z'.
    expect(rec!.until!.startsWith('2026-12-31T00:00:00')).toBe(true);
    expect(rec!.until!.endsWith('Z')).toBe(false);
  });

  it('omits recurrence entirely when repeat is disabled', async () => {
    const { wrapper, vm } = await mountForm(baseEvent());
    vm.enableRecurrence = false;
    await nextTick();

    vm.handleSubmit();

    expect(submittedRecurrence(wrapper)).toBeUndefined();
  });
});

// SCOPE: new-event defaults must come from the user's preferences instead of the
// old hardcoded 1 hour / not-all-day / 24h. REVERT PROOF: restore the
// HOUR_MS-based defaults and every duration assertion here fails.
describe('EventForm new-event defaults from preferences', () => {
  it('sizes a new event with the configured duration, not a hardcoded hour', async () => {
    const { vm } = await mountCreateForm({ [PREF_DEFAULT_EVENT_DURATION]: '30' });

    expect(vm.form.end.getTime() - vm.form.start.getTime()).toBe(30 * MINUTE_MS);
  });

  it('falls back to 60 minutes when the stored duration is not an allowed value', async () => {
    const { vm } = await mountCreateForm({ [PREF_DEFAULT_EVENT_DURATION]: '37' });

    expect(vm.form.end.getTime() - vm.form.start.getTime()).toBe(60 * MINUTE_MS);
  });

  it('starts a new event as all-day when the preference is on', async () => {
    const { vm } = await mountCreateForm({ [PREF_DEFAULT_ALL_DAY]: 'true' });

    expect(vm.form.all_day).toBe(true);
  });

  // EventCreateDialog always binds :initial-all-day, passing undefined when the
  // user opened the dialog from the toolbar rather than by dragging the grid.
  // Without the explicit `initialAllDay: undefined` default in EventForm, Vue's
  // Boolean-prop casting turns that into `false` and the preference is ignored.
  it('still honours the preference when the parent binds initialAllDay as undefined', async () => {
    const { vm } = await mountCreateForm(
      { [PREF_DEFAULT_ALL_DAY]: 'true' },
      { initialAllDay: undefined },
    );

    expect(vm.form.all_day).toBe(true);
  });

  it('lets an explicit grid selection override the all-day preference', async () => {
    // Dragging a time range passes initialAllDay: false — an explicit intent that
    // must beat the stored default.
    const { vm } = await mountCreateForm(
      { [PREF_DEFAULT_ALL_DAY]: 'true' },
      { initialAllDay: false },
    );

    expect(vm.form.all_day).toBe(false);
  });

  it('keeps the edited event\'s own all-day flag regardless of the preference', async () => {
    seedStores({ [PREF_DEFAULT_ALL_DAY]: 'true' });
    const wrapper = mount(EventForm, {
      props: { event: baseEvent({ all_day: false }) },
      shallow: true,
      global: { plugins: [pinia] },
    });

    expect((wrapper.vm as unknown as FormVm).form.all_day).toBe(false);
  });

  it('re-derives the end from the configured duration when the start changes', async () => {
    const { vm } = await mountCreateForm({ [PREF_DEFAULT_EVENT_DURATION]: '120' });

    const newStart = new Date(2026, 4, 4, 9, 0, 0, 0);
    vm.form.start = newStart;
    await nextTick();

    expect(vm.form.end.getTime() - newStart.getTime()).toBe(120 * MINUTE_MS);
  });

  it('applies the configured duration when all-day is switched back off', async () => {
    const { vm } = await mountCreateForm({
      [PREF_DEFAULT_ALL_DAY]: 'true',
      [PREF_DEFAULT_EVENT_DURATION]: '45',
    });
    expect(vm.form.all_day).toBe(true);

    vm.form.all_day = false;
    await nextTick();

    expect(vm.form.end.getTime() - vm.form.start.getTime()).toBe(45 * MINUTE_MS);
  });

  it.each([
    ['24h', '24'],
    ['12h', '12'],
  ])('maps the %s preference to DatePicker hour-format "%s"', async (pref, expected) => {
    const { vm } = await mountCreateForm({ [PREF_TIME_FORMAT]: pref });

    expect(vm.hourFormat).toBe(expected);
  });
});

// SCOPE: the weekly-recurrence day chips follow the first day of the week, like
// the calendar grid, instead of a hardcoded order. Display only — what gets
// submitted is still the set of picked BYDAY codes in the order they were picked.
describe('EventForm weekday chips follow first_day_of_week', () => {
  it.each([
    ['0', ['SU', 'MO', 'TU', 'WE', 'TH', 'FR', 'SA']],
    ['1', ['MO', 'TU', 'WE', 'TH', 'FR', 'SA', 'SU']],
    ['6', ['SA', 'SU', 'MO', 'TU', 'WE', 'TH', 'FR']],
  ])('lays the chips out from weekday %s', async (pref, expected) => {
    const { vm } = await mountCreateForm({ [PREF_FIRST_DAY_OF_WEEK]: pref });

    expect(vm.weekDays.map((d) => d.value)).toEqual(expected);
  });

  it('keeps the picked BYDAY order regardless of the chip order', async () => {
    const { wrapper, vm } = await mountForm(baseEvent());
    const preferences = usePreferencesStore();
    preferences.preferences = { ...preferences.preferences, [PREF_FIRST_DAY_OF_WEEK]: '6' };
    vm.enableRecurrence = true;
    vm.recurrence.frequency = 'WEEKLY';
    vm.recurrence.by_day = ['MO', 'SA'];
    await nextTick();

    vm.handleSubmit();

    expect(submittedRecurrence(wrapper)?.by_day).toEqual(['MO', 'SA']);
  });
});

// SCOPE (#170): task lists (`kind: 'tasks'`) arrive in the calendar store next
// to the calendars. The calendar select reads writableCalendars, which is built
// on eventCalendars, so it never offers a task list — and the default target of
// a new event is never one (the server would answer 400 "This calendar does not
// store events").
describe('EventForm calendar select never offers a task list', () => {
  function mountWithCalendars(calendars: Array<Record<string, unknown>>) {
    const store = useCalendarStore();
    store.calendars = calendars.map((c) => ({
      path: `/c/${c.id}`,
      color: '#3b82f6',
      created_at: '',
      updated_at: '',
      ...c,
    })) as never;
    const wrapper = mount(EventForm, { props: {}, shallow: true, global: { plugins: [pinia] } });
    return wrapper.vm as unknown as FormVm & { calendarSelectOptions: { id: string; name: string }[] };
  }

  it('lists event and mixed calendars only and defaults to the first of them', () => {
    const vm = mountWithCalendars([
      { id: 1, uuid: 'u1', name: 'Tasks', kind: 'tasks' }, // first in the list
      { id: 2, uuid: 'u2', name: 'Personal', kind: 'events' },
      { id: 3, uuid: 'u3', name: 'Team tasks', kind: 'tasks', shared: true, permission: 'read-write' },
      { id: 4, uuid: 'u4', name: 'Old mixed', kind: 'both' },
    ]);

    // REVERT PROOF: without the kind filter "Tasks" is listed AND preselected.
    expect(vm.calendarSelectOptions.map((c) => c.name)).toEqual(['Personal', 'Old mixed']);
    expect(vm.form.calendar_id).toBe('2');
  });

  it('offers nothing (and preselects nothing) when the user only has task lists', () => {
    const vm = mountWithCalendars([
      { id: 1, uuid: 'u1', name: 'Tasks', kind: 'tasks' },
    ]);

    expect(vm.calendarSelectOptions).toEqual([]);
    expect(vm.form.calendar_id).toBe('');
  });
});

// ---- Reminders (#169, spec §10.9) ---------------------------------------------------

describe('EventForm reminders', () => {
  type ReminderVm = FormVm & { reminders: Reminder[] };
  const stored = (over: Partial<Reminder>): Reminder => ({
    index: 0, action: 'display', related: 'start', offset_seconds: -900, at: null, editable: true, ...over,
  });
  const submitted = (wrapper: ReturnType<typeof mount>) => wrapper.emitted('submit')![0]![0] as EventFormData;

  it('puts the block between Description and Repeat', async () => {
    const { wrapper } = await mountCreateForm();
    const html = wrapper.html();
    const desc = html.indexOf('event-description');
    const block = html.indexOf('reminders-block');
    const repeat = html.indexOf('event-recurrence');
    expect(desc).toBeGreaterThan(-1);
    expect(block).toBeGreaterThan(desc);
    expect(repeat).toBeGreaterThan(block);
  });

  it('a new event starts with no reminder and sends no `reminders` key', async () => {
    const { wrapper, vm } = await mountCreateForm();
    expect((vm as ReminderVm).reminders).toEqual([]);
    vm.form.summary = 'x';
    vm.handleSubmit();
    expect(submitted(wrapper)).not.toHaveProperty('reminders');
  });

  it('shows the event\'s own reminders as the initial value', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({ reminders: [stored({ offset_seconds: -900 })] }));
    expect(wrapper.find('[data-test="reminders-block"]').html()).toContain('reminder-field');
    expect((vm as ReminderVm).reminders).toEqual([stored({ offset_seconds: -900 })]);
  });

  it('editing only the title sends no `reminders`, even with foreign ones present', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({
      reminders: [stored({}), stored({ index: 1, action: 'email', editable: false, offset_seconds: -60 })],
    }));
    vm.form.summary = 'Renamed';
    vm.handleSubmit();
    expect(submitted(wrapper)).not.toHaveProperty('reminders');
  });

  it('a date-only change sends no `reminders`', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({ reminders: [stored({})] }));
    vm.form.start = new Date(2026, 1, 12, 11, 0);
    vm.form.end = new Date(2026, 1, 12, 12, 0);
    vm.handleSubmit();
    expect(submitted(wrapper)).not.toHaveProperty('reminders');
  });

  it('removing one chip sends the remaining editable list and not the read-only ones', async () => {
    const at = '2026-11-04T08:00:00Z';
    const { wrapper, vm } = await mountForm(baseEvent({
      reminders: [
        stored({ offset_seconds: -900 }),
        stored({ index: 1, offset_seconds: -3600 }),
        stored({ index: 2, offset_seconds: null, at }),
        stored({ index: 3, action: 'email', editable: false, offset_seconds: -60 }),
      ],
    }));
    const r = (vm as ReminderVm);
    r.reminders = r.reminders.filter((x) => x.offset_seconds !== -3600);
    vm.handleSubmit();
    // The absolute one goes back as the `at` the server returned.
    expect(submitted(wrapper).reminders).toEqual([{ offset_seconds: -900 }, { at }]);
  });

  it('adding a reminder to a new event sends it', async () => {
    const { wrapper, vm } = await mountCreateForm();
    (vm as ReminderVm).reminders = [offsetReminder(-900)];
    vm.form.summary = 'x';
    vm.handleSubmit();
    expect(submitted(wrapper).reminders).toEqual([{ offset_seconds: -900 }]);
  });

  it('switching all-day <-> timed maps the editable ones and sends the result', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({
      all_day: true,
      reminders: [stored({ offset_seconds: -54000 }), stored({ index: 1, offset_seconds: 32400 })],
    }));
    vm.form.all_day = false;
    await nextTick();
    expect((vm as ReminderVm).reminders.map((r) => r.offset_seconds)).toEqual([-86400, 0]);
    vm.form.all_day = true;
    await nextTick();
    expect((vm as ReminderVm).reminders.map((r) => r.offset_seconds)).toEqual([-54000, 32400]);
    // Back to where it started: nothing changed, nothing sent.
    vm.handleSubmit();
    expect(submitted(wrapper)).not.toHaveProperty('reminders');
  });

  it('is absent for a calendar shared with the user (read and read-write) and present for an owned one', async () => {
    const { wrapper, vm } = await mountCreateForm();
    const store = useCalendarStore();
    store.calendars = [
      { id: 1, uuid: 'u1', path: '/c/1', name: 'Work', color: '#3b82f6', shared: false, created_at: '', updated_at: '' },
      { id: 2, uuid: 'u2', path: '/c/2', name: 'Team', color: '#3b82f6', shared: true, permission: 'read-write', created_at: '', updated_at: '' },
      { id: 3, uuid: 'u3', path: '/c/3', name: 'Look', color: '#3b82f6', shared: true, permission: 'read', created_at: '', updated_at: '' },
    ] as never;
    vm.form.calendar_id = '1';
    await nextTick();
    expect(wrapper.find('[data-test="reminders-block"]').exists()).toBe(true);
    vm.form.calendar_id = '2';
    await nextTick();
    expect(wrapper.find('[data-test="reminders-block"]').exists()).toBe(false);
    vm.form.calendar_id = '3';
    await nextTick();
    expect(wrapper.find('[data-test="reminders-block"]').exists()).toBe(false);
  });

  it('a shared calendar\'s form never sends `reminders`', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({ calendar_id: 2, reminders: [stored({})] }));
    useCalendarStore().calendars = [
      { id: 2, uuid: 'u2', path: '/c/2', name: 'Team', color: '#3b82f6', shared: true, permission: 'read-write', created_at: '', updated_at: '' },
    ] as never;
    await nextTick();
    (vm as ReminderVm).reminders = [];
    vm.handleSubmit();
    expect(submitted(wrapper)).not.toHaveProperty('reminders');
  });
});

// #270: the Enter guard alone let an incomplete date through. On blur PrimeVue
// puts the previous value back into the field, so Save then sent the old date.
describe('EventForm rejects an incomplete typed date on blur and Save', () => {
  type DateFieldVm = FormVm & { errors: Record<string, string> };
  const FORMAT_24 = 'Use the format YYYY-MM-DD HH:MM';

  // The shallow DatePicker stub re-emits what the real picker emits: `input`
  // with the native event, `blur` with { originalEvent, value } before it puts
  // the previous value back, `keydown` for Enter.
  const picker = (wrapper: ReturnType<typeof mount>, id: string) => {
    const found = wrapper.findAllComponents({ name: 'DatePicker' }).find(c => c.attributes('id') === id);
    expect(found).toBeTruthy();
    return found!;
  };
  const typeInto = (wrapper: ReturnType<typeof mount>, id: string, text: string) => {
    const target = { value: text } as HTMLInputElement;
    picker(wrapper, id).vm.$emit('input', { target } as unknown as Event);
  };
  const blur = (wrapper: ReturnType<typeof mount>, id: string, text: string) => {
    picker(wrapper, id).vm.$emit('blur', { originalEvent: new Event('blur'), value: text });
  };

  async function timedForm() {
    const mounted = await mountForm(baseEvent());
    mounted.vm.form.all_day = false;
    await nextTick();
    return { ...mounted, vm: mounted.vm as DateFieldVm };
  }

  it('shows the Enter error when the field is left with an incomplete date', async () => {
    const { wrapper, vm } = await timedForm();
    typeInto(wrapper, 'event-start', '2026-12-0');
    blur(wrapper, 'event-start', '2026-12-0');
    await nextTick();

    expect(vm.errors.start).toBe(FORMAT_24);
    expect(wrapper.text()).toContain(FORMAT_24);
  });

  it('does not save the previous date after the field put it back', async () => {
    const { wrapper, vm } = await timedForm();
    const before = vm.form.end.getTime();
    typeInto(wrapper, 'event-end', '2026-12-0');
    // In the browser the popup's closing re-render puts the old value back
    // even before the blur, so blur reports the old, valid text.
    blur(wrapper, 'event-end', '2026-02-09 12:00');
    await nextTick();
    expect(vm.errors.end).toBe(FORMAT_24);
    // PrimeVue has put the old value back; the form still holds it.
    expect(vm.form.end.getTime()).toBe(before);

    vm.handleSubmit();

    expect(wrapper.emitted('submit')).toBeFalsy();
    expect(vm.errors.end).toBe(FORMAT_24);
  });

  it('puts the typed text back into the field after the picker restored the old one', async () => {
    const { wrapper } = await timedForm();
    typeInto(wrapper, 'event-start', '2026-12-0');
    const input = document.createElement('input');
    input.value = '2026-02-09 11:00'; // what the picker put back
    const originalEvent = new Event('blur');
    Object.defineProperty(originalEvent, 'target', { value: input });
    picker(wrapper, 'event-start').vm.$emit('blur', { originalEvent, value: input.value });
    await nextTick();
    await nextTick();

    expect(input.value).toBe('2026-12-0');
  });

  it('refuses Save even when no blur came first', async () => {
    const { wrapper, vm } = await timedForm();
    typeInto(wrapper, 'event-start', '2026-12-0');

    vm.handleSubmit();

    expect(wrapper.emitted('submit')).toBeFalsy();
    expect(vm.errors.start).toBe(FORMAT_24);
  });

  it('uses the 12-hour message on the 12-hour clock', async () => {
    seedStores({ [PREF_TIME_FORMAT]: '12h' });
    const wrapper = mount(EventForm, { props: { event: baseEvent() }, shallow: true, global: { plugins: [pinia] } });
    const vm = wrapper.vm as unknown as DateFieldVm;
    blur(wrapper, 'event-start', '2026-12-01 09:30');
    vm.handleSubmit();

    expect(wrapper.emitted('submit')).toBeFalsy();
    expect(vm.errors.start).toBe('Use the format YYYY-MM-DD hh:mm AM/PM');
  });

  it('saves once a complete date is typed', async () => {
    const { wrapper, vm } = await timedForm();
    typeInto(wrapper, 'event-start', '2026-12-0');
    blur(wrapper, 'event-start', '2026-12-0');
    typeInto(wrapper, 'event-start', '2026-02-09 09:30');
    blur(wrapper, 'event-start', '2026-02-09 09:30');

    vm.handleSubmit();

    expect(vm.errors.start).toBeUndefined();
    const payload = wrapper.emitted('submit')![0]![0] as EventFormData;
    expect(payload.start).toEqual(new Date(2026, 1, 9, 9, 30, 0, 0));
  });

  it('saves once a day is picked in the popup', async () => {
    const { wrapper, vm } = await timedForm();
    blur(wrapper, 'event-start', '2026-12-0');
    picker(wrapper, 'event-start').vm.$emit('date-select', new Date(2026, 1, 9, 10, 0));
    await nextTick();

    expect(vm.errors.start).toBeUndefined();
    vm.handleSubmit();
    expect(wrapper.emitted('submit')).toBeTruthy();
  });

  it('refuses an all-day field too, with the date-only format', async () => {
    const { wrapper, vm } = await mountForm(baseEvent({ all_day: true, start: '2026-02-09', end: '2026-02-10' }));
    blur(wrapper, 'event-start', '2026-12-0');
    vm.handleSubmit();

    expect((vm as DateFieldVm).errors.start).toBe('Use the format YYYY-MM-DD');
    expect(wrapper.emitted('submit')).toBeFalsy();
  });

  it('forgets the typed text when all-day is switched', async () => {
    const { wrapper, vm } = await timedForm();
    typeInto(wrapper, 'event-start', '2026-12-0');
    blur(wrapper, 'event-start', '2026-12-0');
    vm.form.all_day = true;
    await nextTick();

    expect(vm.errors.start).toBeUndefined();
    vm.handleSubmit();
    expect(wrapper.emitted('submit')).toBeTruthy();
  });

  // A new event's End follows its Start. The field then shows the new end,
  // so the incomplete text typed into it before is gone.
  it('forgets the typed End text when a new Start moves the End', async () => {
    const { wrapper, vm: formVm } = await mountCreateForm({ [PREF_DEFAULT_ALL_DAY]: 'false' });
    const vm = formVm as DateFieldVm;
    vm.form.summary = 'Planning';
    typeInto(wrapper, 'event-end', '2026-12-0');
    blur(wrapper, 'event-end', '2026-12-0');
    await nextTick();
    expect(vm.errors.end).toBe(FORMAT_24);

    typeInto(wrapper, 'event-start', '2026-03-10 10:00');
    await nextTick();

    expect(vm.errors.end).toBeUndefined();
    vm.handleSubmit();
    expect(vm.errors.end).toBeUndefined();
    const payload = wrapper.emitted('submit')![0]![0] as EventFormData;
    expect(payload.end).toEqual(new Date(2026, 2, 10, 11, 0, 0, 0));
  });

  it('forgets the typed text when the form sets the date itself', async () => {
    const { wrapper, vm } = await timedForm();
    typeInto(wrapper, 'event-start', '2026-12-0');
    blur(wrapper, 'event-start', '2026-12-0');
    await nextTick();
    expect(vm.errors.start).toBe(FORMAT_24);

    vm.form.start = new Date(2026, 1, 9, 10, 0);
    await nextTick();

    expect(vm.errors.start).toBeUndefined();
    vm.handleSubmit();
    expect(wrapper.emitted('submit')).toBeTruthy();
  });
});

// The all-day Start and End fields: the real PrimeVue DatePicker parses the
// date-only text itself. `2026-12-0` is not a date to it, so it keeps the
// previous value, puts it back into the field on blur, and Save sent that
// previous date without a word.
describe('EventForm rejects an incomplete typed date in an all-day field', () => {
  type DateFieldVm = FormVm & { errors: Record<string, string> };
  const FORMAT_DATE = 'Use the format YYYY-MM-DD';

  async function allDayForm() {
    seedStores();
    const wrapper = mount(EventForm, {
      props: { event: baseEvent({ all_day: true, start: '2026-02-09T00:00:00', end: '2026-02-10T00:00:00' }) },
      shallow: true,
      attachTo: document.body,
      global: { plugins: [pinia, PrimeVue], stubs: { DatePicker: false, InputText: false } },
    });
    await nextTick();
    return { wrapper, vm: wrapper.vm as unknown as DateFieldVm };
  }

  const field = (wrapper: ReturnType<typeof mount>, id: string) => {
    const found = wrapper.findAllComponents({ name: 'DatePicker' }).find(c => c.attributes('id') === id);
    expect(found).toBeTruthy();
    return found!.find('input');
  };

  async function typeAndLeave(wrapper: ReturnType<typeof mount>, id: string, text: string) {
    const input = field(wrapper, id);
    (input.element as HTMLInputElement).value = text;
    await input.trigger('input');
    await input.trigger('blur');
    await nextTick();
    await nextTick();
    return input.element as HTMLInputElement;
  }

  it('shows the date-only format error on blur and keeps the typed text', async () => {
    const { wrapper, vm } = await allDayForm();
    const input = await typeAndLeave(wrapper, 'event-start', '2026-12-0');

    expect(vm.errors.start).toBe(FORMAT_DATE);
    expect(wrapper.text()).toContain(FORMAT_DATE);
    expect(input.value).toBe('2026-12-0');
    wrapper.unmount();
  });

  it('does not save the previous date', async () => {
    const { wrapper, vm } = await allDayForm();
    await typeAndLeave(wrapper, 'event-end', '2026-12-0');

    vm.handleSubmit();

    expect(wrapper.emitted('submit')).toBeFalsy();
    expect(vm.errors.end).toBe(FORMAT_DATE);
    wrapper.unmount();
  });

  it('uses the date-only message on the 12-hour clock too', async () => {
    seedStores({ [PREF_TIME_FORMAT]: '12h' });
    const { wrapper, vm } = await allDayForm();
    await typeAndLeave(wrapper, 'event-start', '2026-12-0');

    vm.handleSubmit();

    expect(wrapper.emitted('submit')).toBeFalsy();
    expect(vm.errors.start).toBe(FORMAT_DATE);
    wrapper.unmount();
  });

  it('does not commit a short day while it is being typed', async () => {
    const { wrapper, vm } = await allDayForm();
    const before = vm.form.end.getTime();
    const input = field(wrapper, 'event-end');

    // `2026-12-2` on the way to `2026-12-20`: committing it would rewrite the
    // field to `2026-12-02` under the cursor, and the next digit would make
    // it `2026-12-002`.
    (input.element as HTMLInputElement).value = '2026-12-2';
    await input.trigger('input');
    await nextTick();
    await nextTick();

    expect(vm.form.end.getTime()).toBe(before);
    expect((input.element as HTMLInputElement).value).toBe('2026-12-2');

    (input.element as HTMLInputElement).value = '2026-12-20';
    await input.trigger('input');
    await nextTick();

    expect(vm.form.end).toEqual(new Date(2026, 11, 20));
    wrapper.unmount();
  });

  it('saves the typed date once it is complete', async () => {
    const { wrapper, vm } = await allDayForm();
    await typeAndLeave(wrapper, 'event-start', '2026-12-0');
    await typeAndLeave(wrapper, 'event-start', '2026-02-08');

    vm.handleSubmit();

    expect(vm.errors.start).toBeUndefined();
    const payload = wrapper.emitted('submit')![0]![0] as EventFormData;
    expect(payload.all_day).toBe(true);
    expect(new Date(payload.start).getDate()).toBe(8);
    wrapper.unmount();
  });
});

// The timed Start and End fields on the 12-hour clock: there PrimeVue's own
// parser reads a one-digit day (`2026-12-2 11:00 AM`, typed on the way to
// `2026-12-20`), committed it and rewrote the field to `2026-12-02 11:00 AM`
// under the cursor, so the next digit made it `2026-12-002 11:00 AM`.
describe('EventForm timed fields on the 12-hour clock commit a complete date only', () => {
  async function twelveHourForm() {
    seedStores({ [PREF_TIME_FORMAT]: '12h' });
    const wrapper = mount(EventForm, {
      props: { event: baseEvent() },
      shallow: true,
      attachTo: document.body,
      global: { plugins: [pinia, PrimeVue], stubs: { DatePicker: false, InputText: false } },
    });
    await nextTick();
    return { wrapper, vm: wrapper.vm as unknown as FormVm };
  }

  const field = (wrapper: ReturnType<typeof mount>, id: string) => {
    const found = wrapper.findAllComponents({ name: 'DatePicker' }).find(c => c.attributes('id') === id);
    expect(found).toBeTruthy();
    return found!.find('input');
  };

  it.each(['event-start', 'event-end'] as const)('%s: does not commit a short day while it is being typed', async (id) => {
    const { wrapper, vm } = await twelveHourForm();
    const key = id === 'event-start' ? 'start' : 'end';
    const before = vm.form[key].getTime();
    const input = field(wrapper, id);

    (input.element as HTMLInputElement).value = '2026-12-2 11:00 AM';
    await input.trigger('input');
    await nextTick();
    await nextTick();

    expect(vm.form[key].getTime()).toBe(before);
    expect((input.element as HTMLInputElement).value).toBe('2026-12-2 11:00 AM');

    (input.element as HTMLInputElement).value = '2026-12-20 11:00 AM';
    await input.trigger('input');
    await nextTick();

    expect(vm.form[key]).toEqual(new Date(2026, 11, 20, 11, 0, 0, 0));
    wrapper.unmount();
  });
});

// PrimeVue's DatePicker (4.5.5) starts listening for a click outside its popup
// only once the popup's enter transition has ended. A click on another field
// before that left the popup open with the focus elsewhere, where it could
// cover the Title field and take the next click on it as a day.
describe('EventForm date popups close on a click outside at once', () => {
  let wrapper: ReturnType<typeof mount> | undefined;

  // A popup is teleported to the body and may outlive its form.
  afterEach(() => {
    wrapper?.unmount();
    wrapper = undefined;
    document.querySelectorAll('.p-datepicker-panel').forEach(panel => panel.remove());
  });

  async function formWithRealPickers() {
    seedStores();
    wrapper = mount(EventForm, {
      props: { event: baseEvent() },
      shallow: true,
      attachTo: document.body,
      global: {
        plugins: [pinia, PrimeVue],
        stubs: { DatePicker: false, InputText: false, Portal: false, teleport: false, transition: false },
      },
    });
    await nextTick();
    return wrapper;
  }

  const popups = () => document.querySelectorAll('.p-datepicker-panel').length;

  it.each(['event-start', 'event-end'])('%s: a click on the Title right after opening closes the popup', async (id) => {
    await formWithRealPickers();
    const picker = wrapper!.findAllComponents({ name: 'DatePicker' }).find(c => c.attributes('id') === id)!;
    await picker.find('input').trigger('focus');
    await nextTick();
    expect(popups()).toBe(1);

    // Still inside the enter transition: no animation frame has run yet.
    document.getElementById('event-title')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    // Poll instead of one fixed 50 ms wait, which a slow runner can outlast
    // (#277, finding 22).
    await vi.waitFor(() => expect(popups()).toBe(0));
  });

  it('closes the popup for a click outside once it is open', async () => {
    await formWithRealPickers();
    const picker = wrapper!.findAllComponents({ name: 'DatePicker' }).find(c => c.attributes('id') === 'event-start')!;
    await picker.find('input').trigger('focus');
    await new Promise(resolve => setTimeout(resolve, 100));

    document.getElementById('event-title')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    // Poll instead of one fixed 50 ms wait, which a slow runner can outlast
    // (#277, finding 22).
    await vi.waitFor(() => expect(popups()).toBe(0));
  });

  it('keeps the popup open for a click inside it', async () => {
    await formWithRealPickers();
    const picker = wrapper!.findAllComponents({ name: 'DatePicker' }).find(c => c.attributes('id') === 'event-start')!;
    await picker.find('input').trigger('focus');
    await nextTick();

    document.querySelector('.p-datepicker-panel')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    await nextTick();
    await new Promise(resolve => setTimeout(resolve, 50));

    expect(popups()).toBe(1);
  });
});

// Through the rendered template (#277, finding 2): the tests above set the
// component's state on wrapper.vm (shallow-mounted) and call handleSubmit.
describe('EventForm submit through the rendered form (DOM)', () => {
  // The row of an "Ends" option: its radio button and the input next to it.
  const recEndRow = (wrapper: ReturnType<typeof mount>, radioId: string) =>
    new DOMWrapper(field(wrapper, radioId).element.closest('.flex.items-center.gap-2')!);
  // The element around the label with that text (the label's parent).
  const labelledRow = (wrapper: ReturnType<typeof mount>, text: string) => {
    const label = wrapper.findAll('label').find((l) => l.text().trim() === text);
    if (!label) throw new Error(`no label "${text}"`);
    return new DOMWrapper(label.element.parentElement!);
  };
  // PrimeVue's InputNumber takes the typed text into its model on blur.
  const typeIntoNumber = async (row: DOMWrapper<Element>, text: string) => {
    const input = row.find('.p-inputnumber input');
    await input.setValue(text);
    await input.trigger('blur');
  };

  it('emits what is typed and switched when Save is clicked', async () => {
    seedStores();
    const wrapper = mountRendered(EventForm, { props: { event: baseEvent() }, global: { plugins: [pinia] } });
    await nextTick();
    await typeIntoField(wrapper, 'event-title', '  Planning review ');
    await typeIntoField(wrapper, 'event-location', 'Room 4');
    await typeIntoField(wrapper, 'event-description', 'Bring the numbers');
    await field(wrapper, 'event-recurrence').setValue(true);
    await chooseOption(wrapper, labelledRow(wrapper, 'Frequency').find('.p-select'), 'Monthly');
    await typeIntoNumber(labelledRow(wrapper, 'Every'), '2');
    await field(wrapper, 'rec-count').setValue(true);
    await typeIntoNumber(recEndRow(wrapper, 'rec-count'), '7');

    await clickSubmit(wrapper);

    const emitted = wrapper.emitted('submit');
    expect(emitted).toHaveLength(1);
    const payload = emitted![0]![0] as EventFormData;
    expect(payload).toMatchObject({
      summary: 'Planning review',
      location: 'Room 4',
      description: 'Bring the numbers',
      all_day: false,
      start: new Date(2026, 1, 9, 11, 0),
      end: new Date(2026, 1, 9, 12, 0),
    });
    expect(payload.recurrence).toEqual({ frequency: 'MONTHLY', interval: 2, count: 7 });
    wrapper.unmount();
  });

  it('emits the until date picked in the "On" option and no count', async () => {
    seedStores();
    const wrapper = mountRendered(EventForm, { props: { event: baseEvent() }, global: { plugins: [pinia] } });
    await nextTick();
    await field(wrapper, 'event-recurrence').setValue(true);
    await field(wrapper, 'rec-until').setValue(true);
    const until = recEndRow(wrapper, 'rec-until').find('input:not([type="radio"])');
    await until.setValue('2026-12-31');
    await until.trigger('blur');

    await clickSubmit(wrapper);

    const payload = wrapper.emitted('submit')![0]![0] as EventFormData;
    expect(payload.recurrence).toEqual({
      frequency: 'WEEKLY',
      interval: 1,
      until: toRFC3339(new Date(2026, 11, 31, 0, 0, 0)),
    });
    wrapper.unmount();
  });

  it('emits neither count nor until once "Never" is picked again', async () => {
    seedStores();
    const event = baseEvent({ is_recurring: true, recurrence: { frequency: 'DAILY', interval: 1, count: 5 } } as never);
    const wrapper = mountRendered(EventForm, { props: { event }, global: { plugins: [pinia] } });
    await nextTick();
    expect((field(wrapper, 'rec-count').element as HTMLInputElement).checked).toBe(true);
    await field(wrapper, 'rec-never').setValue(true);

    await clickSubmit(wrapper);

    const payload = wrapper.emitted('submit')![0]![0] as EventFormData;
    expect(payload.recurrence).toEqual({ frequency: 'DAILY', interval: 1 });
    wrapper.unmount();
  });

  it('emits the calendar picked in the select', async () => {
    const { store } = seedStores();
    store.calendars = [
      ...store.calendars,
      { id: 2, uuid: 'u2', path: '/c/2', name: 'Home', color: '#22c55e', shared: false, created_at: '', updated_at: '' } as never,
    ];
    const wrapper = mountRendered(EventForm, { props: { event: baseEvent() }, global: { plugins: [pinia] } });
    await nextTick();
    await chooseOption(wrapper, 'event-calendar', 'Home');

    await clickSubmit(wrapper);

    expect((wrapper.emitted('submit')![0]![0] as EventFormData).calendar_id).toBe('2');
    wrapper.unmount();
  });

  // 11:00-12:00 on one day used to be stored without a length (#315).
  it('emits a one-day event when the All day switch is turned on', async () => {
    seedStores();
    const wrapper = mountRendered(EventForm, { props: { event: baseEvent() }, global: { plugins: [pinia] } });
    await nextTick();
    await field(wrapper, 'event-allday').setValue(true);

    await clickSubmit(wrapper);

    const payload = wrapper.emitted('submit')![0]![0] as EventFormData;
    expect(payload.all_day).toBe(true);
    expect([payload.start, payload.end]).toEqual([new Date(2026, 1, 9), new Date(2026, 1, 10)]);
    wrapper.unmount();
  });

  it('emits nothing for a blank title', async () => {
    seedStores();
    const wrapper = mountRendered(EventForm, { props: { event: baseEvent() }, global: { plugins: [pinia] } });
    await nextTick();
    await typeIntoField(wrapper, 'event-title', '   ');

    await clickSubmit(wrapper);

    expect(wrapper.emitted('submit')).toBeUndefined();
    wrapper.unmount();
  });
});
