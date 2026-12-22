// @vitest-environment nuxt
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { mount } from '@vue/test-utils';
import { nextTick } from 'vue';
import { createTestingPinia } from '@pinia/testing';
import { mockNuxtImport } from '@nuxt/test-utils/runtime';
import CalendarPage from './index.vue';
import { useCalendarStore } from '~/stores/calendars';
import { usePreferencesStore, PREF_FIRST_DAY_OF_WEEK, PREF_TIME_FORMAT } from '~/stores/preferences';
import CalendarSidebar from '~/components/calendar/CalendarSidebar.vue';
import EventDetailDialog from '~/components/calendar/EventDetailDialog.vue';
import ShareDialog from '~/components/sharing/ShareDialog.vue';
import type { Calendar, CalendarEvent } from '~/types/calendar';

// SCOPE: the changeView() guard on the calendar page (#26). The view SelectButton
// can deselect and emit `null`; before the fix changeView passed that straight to
// FullCalendar's getApi().changeView(null), which throws and blanks the calendar.
// The guard drops any value that isn't a known view. These tests inject a fake
// FullCalendar api and assert the happy path still switches while null / unknown
// views are no-ops. REVERT PROOF: with the guard removed, the null case calls
// api.changeView(null) and the "not.toHaveBeenCalled" assertion fails.

// useConfirm() (explicit import) needs a ConfirmationService provider a bare mount
// lacks — stub the module so the page's setup runs.
vi.mock('primevue/useconfirm', () => ({
  useConfirm: () => ({ require: vi.fn() }),
}));

// useAppToast() calls PrimeVue's useToast(), which needs a ToastService provider;
// replace it with an inert stub (self-contained factory — mockNuxtImport hoists it).
mockNuxtImport('useAppToast', () => {
  return () => ({
    success: vi.fn(),
    error: vi.fn(),
    warn: vi.fn(),
    info: vi.fn(),
  });
});

// Global search deep-links into this page via the route query, so the
// route is mocked with a mutable object each test can rewrite before mounting.
// Default {} keeps the pre-existing specs on the "no deep link" path.
const { routeStub, navigateToMock } = vi.hoisted(() => ({
  routeStub: { query: {} as Record<string, string> },
  navigateToMock: vi.fn(),
}));
mockNuxtImport('useRoute', () => () => routeStub as never);
mockNuxtImport('navigateTo', () => navigateToMock);

interface CalendarApi {
  changeView: ReturnType<typeof vi.fn>;
  gotoDate: ReturnType<typeof vi.fn>;
}
interface PageVm {
  changeView: (view: string | null | undefined) => void;
  applyDeepLink: () => Promise<void>;
  selectedEvent: CalendarEvent | null;
  showDetailDialog: boolean;
  calendarRef: { getApi: () => CalendarApi } | undefined;
  calendarOptions: {
    slotMinTime?: string;
    slotMaxTime?: string;
    scrollTime?: string;
    [k: string]: unknown;
  };
}

async function mountPage() {
  const pinia = createTestingPinia({ stubActions: true });
  const wrapper = mount(CalendarPage, {
    shallow: true, // stub FullCalendar + all dialog children
    global: { plugins: [pinia] },
  });
  await nextTick();
  const vm = wrapper.vm as unknown as PageVm;
  // Inject a fake FullCalendar api so the happy path is observable without a real
  // FullCalendar instance (it never mounts under a shallow ClientOnly stub).
  const api: CalendarApi = { changeView: vi.fn(), gotoDate: vi.fn() };
  vm.calendarRef = { getApi: () => api };
  return { wrapper, vm, api, store: useCalendarStore(), prefs: usePreferencesStore() };
}

beforeEach(() => {
  vi.stubGlobal('$fetch', vi.fn());
  routeStub.query = {};
  navigateToMock.mockReset();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('calendar page changeView guard (#26)', () => {
  it('switches to a valid view through the FullCalendar api', async () => {
    const { vm, api, store } = await mountPage();

    vm.changeView('timeGridWeek');

    expect(api.changeView).toHaveBeenCalledWith('timeGridWeek');
    expect(store.setCurrentView).toHaveBeenCalledWith('timeGridWeek');
  });

  it('ignores a null view (SelectButton deselect) instead of crashing FullCalendar', async () => {
    const { vm, api, store } = await mountPage();

    vm.changeView(null);

    // Belt-and-suspenders guard: null never reaches FullCalendar or the store.
    expect(api.changeView).not.toHaveBeenCalled();
    expect(store.setCurrentView).not.toHaveBeenCalled();
  });

  it('ignores an unknown view string', async () => {
    const { vm, api } = await mountPage();

    vm.changeView('listWeek');

    expect(api.changeView).not.toHaveBeenCalled();
  });
});

// SCOPE: the global-search deep link. /calendar?date=&event=&cal=
// must jump the view to the date and open that event's detail dialog, then drop
// the params so re-picking the same result (or a reload) behaves sanely.
describe('global search deep link', () => {
  function occurrence(overrides: Partial<CalendarEvent> = {}): CalendarEvent {
    return {
      id: 'ev-1',
      calendar_id: 7,
      uid: 'uid-1',
      summary: 'Team Standup',
      start: '2026-06-16T09:00:00+02:00',
      end: '2026-06-16T09:30:00+02:00',
      all_day: false,
      is_recurring: false,
      ...overrides,
    };
  }

  // onMounted runs applyDeepLink once — that IS the first-load path, but it fires
  // before a test can seed store.events, so reset the observers afterwards and let
  // each test assert its own explicit invocation.
  async function mountForDeepLink() {
    const ctx = await mountPage();
    vi.mocked(ctx.store.getEvent).mockReset();
    vi.mocked(ctx.store.fetchEventOccurrence).mockReset();
    vi.mocked(ctx.store.setCurrentDate).mockClear();
    navigateToMock.mockReset();
    return ctx;
  }

  it('does nothing without deep-link params', async () => {
    const { vm, api, store } = await mountForDeepLink();

    await vm.applyDeepLink();

    expect(api.gotoDate).not.toHaveBeenCalled();
    expect(store.getEvent).not.toHaveBeenCalled();
    expect(navigateToMock).not.toHaveBeenCalled();
    expect(vm.showDetailDialog).toBe(false);
  });

  it('jumps to the date, fetches the event and strips the params', async () => {
    routeStub.query = { date: '2026-06-16', event: 'ev-1', cal: '7' };
    const { vm, api, store } = await mountForDeepLink();
    // No `recurrence` param: a plain event is resolved by id, which is what
    // GET /events/:id can answer correctly.
    vi.mocked(store.getEvent).mockResolvedValue(occurrence());

    await vm.applyDeepLink();

    // Parsed as LOCAL midnight — a bare 'YYYY-MM-DD' would be UTC and could land
    // on the 15th west of Greenwich.
    const jumped = api.gotoDate.mock.calls[0]![0] as Date;
    expect([jumped.getFullYear(), jumped.getMonth(), jumped.getDate()]).toEqual([2026, 5, 16]);
    expect(store.setCurrentDate).toHaveBeenCalled();
    // The numeric calendar id from the link; the store maps it to the UUID (#52).
    expect(store.getEvent).toHaveBeenCalledWith('7', 'ev-1');
    expect(vm.showDetailDialog).toBe(true);
    expect(navigateToMock).toHaveBeenCalledWith({ path: '/calendar', query: {} }, { replace: true });
  });

  // REVERT PROOF for the recurring deep link: the target date is normally OUTSIDE
  // the range FullCalendar has fetched (the refetch that gotoDate triggers is async
  // and lands later), so store.events misses and the old code fell through to
  // getEvent — which returns the series MASTER because GET /events/:id does no
  // recurrence expansion. That opened a dialog for 5 January while the grid sat on
  // 15 September. The occurrence is now resolved from the expanded target day.
  it('resolves a recurring occurrence from the target day instead of the series master', async () => {
    routeStub.query = {
      date: '2026-09-15',
      event: 'ev-1',
      cal: '7',
      recurrence: '2026-09-15T07:00:00Z',
    };
    const { vm, store } = await mountForDeepLink();
    // store.events holds the CURRENT month only — the September occurrence is absent.
    store.events = [];
    const resolved = occurrence({
      start: '2026-09-15T09:00:00+02:00',
      end: '2026-09-15T09:30:00+02:00',
      recurrence_id: '2026-09-15T07:00:00Z',
      is_recurring: true,
    });
    vi.mocked(store.fetchEventOccurrence).mockResolvedValue(resolved);

    await vm.applyDeepLink();

    expect(store.fetchEventOccurrence).toHaveBeenCalledWith(
      '7',
      'ev-1',
      '2026-09-15T07:00:00Z',
      expect.any(Date)
    );
    // The series master (getEvent) must NOT be what opens.
    expect(store.getEvent).not.toHaveBeenCalled();
    expect(vm.selectedEvent?.start).toBe('2026-09-15T09:00:00+02:00');
    expect(vm.showDetailDialog).toBe(true);
  });

  it('warns instead of opening the wrong date when the occurrence is gone', async () => {
    routeStub.query = {
      date: '2026-09-15',
      event: 'ev-1',
      cal: '7',
      recurrence: '2026-09-15T07:00:00Z',
    };
    const { vm, store } = await mountForDeepLink();
    store.events = [];
    vi.mocked(store.fetchEventOccurrence).mockResolvedValue(null);

    await vm.applyDeepLink();

    expect(vm.showDetailDialog).toBe(false);
    expect(store.getEvent).not.toHaveBeenCalled();
  });

  // #170: the search page links a calendars-group hit as /calendar?cal=<id>.
  // There is nothing to jump to or open, but the param must not stay in the URL.
  it('consumes a lone ?cal= from a calendar search hit without jumping or opening anything', async () => {
    routeStub.query = { cal: '7', view: 'timeGridWeek' };
    const { vm, api, store } = await mountForDeepLink();

    await vm.applyDeepLink();

    expect(api.gotoDate).not.toHaveBeenCalled();
    expect(store.setCurrentDate).not.toHaveBeenCalled();
    expect(store.getEvent).not.toHaveBeenCalled();
    expect(store.fetchEventOccurrence).not.toHaveBeenCalled();
    expect(vm.showDetailDialog).toBe(false);
    expect(navigateToMock).toHaveBeenCalledWith(
      { path: '/calendar', query: { view: 'timeGridWeek' } },
      { replace: true }
    );
  });

  it('keeps unrelated query params when consuming the deep link', async () => {
    routeStub.query = { date: '2026-06-16', view: 'timeGridWeek' };
    const { vm } = await mountForDeepLink();

    await vm.applyDeepLink();

    // Only the four deep-link params are stripped — a param another feature adds must
    // survive being consumed here.
    expect(navigateToMock).toHaveBeenCalledWith(
      { path: '/calendar', query: { view: 'timeGridWeek' } },
      { replace: true }
    );
  });

  it('prefers the already-loaded occurrence over refetching the series', async () => {
    routeStub.query = {
      date: '2026-06-16',
      event: 'ev-1',
      cal: '7',
      recurrence: '2026-06-16T07:00:00Z',
    };
    const { vm, store } = await mountForDeepLink();
    store.events = [
      occurrence({ recurrence_id: '2026-06-15T07:00:00Z', summary: 'Wrong occurrence' }),
      occurrence({ recurrence_id: '2026-06-16T07:00:00Z' }),
    ];

    await vm.applyDeepLink();

    // Matching on id alone would have opened the 15th's occurrence (every expanded
    // instance shares the series id).
    expect(vm.selectedEvent?.recurrence_id).toBe('2026-06-16T07:00:00Z');
    expect(vm.selectedEvent?.summary).toBe('Team Standup');
    expect(store.getEvent).not.toHaveBeenCalled();
    expect(vm.showDetailDialog).toBe(true);
  });
});

// SCOPE: the time-axis window on week/day views (#28). The old options clamped
// the axis to 06:00–22:00, hiding events outside those hours with no scroll
// access. The fix shows the full day and only scrolls the viewport to the
// morning. REVERT PROOF: restore slotMinTime '06:00:00' / slotMaxTime '22:00:00'
// and these assertions fail.
describe('calendar time-axis window (#28)', () => {
  it('exposes the full 24h day and scrolls to the morning instead of clamping 06:00–22:00', async () => {
    const { vm } = await mountPage();

    const opts = vm.calendarOptions;
    expect(opts.slotMinTime).toBe('00:00:00');
    expect(opts.slotMaxTime).toBe('24:00:00');
    // Viewport still opens around the morning hours.
    expect(opts.scrollTime).toBe('07:00:00');
  });
});

// SCOPE: the grid must actually follow the user's time_format preference
// — a setting that saves but changes nothing is not done.
describe('calendar time format preference', () => {
  it('renders slot labels and event times in 24h by default', async () => {
    const { vm } = await mountPage();

    expect(vm.calendarOptions.slotLabelFormat).toMatchObject({ hour12: false });
    expect(vm.calendarOptions.eventTimeFormat).toMatchObject({ hour12: false });
  });

  it('flips both formats to 12h when the preference says so', async () => {
    const { vm, prefs } = await mountPage();

    prefs.preferences = { ...prefs.preferences, [PREF_TIME_FORMAT]: '12h' };
    await nextTick();

    expect(vm.calendarOptions.slotLabelFormat).toMatchObject({ hour12: true });
    expect(vm.calendarOptions.eventTimeFormat).toMatchObject({ hour12: true });
  });
});

// SCOPE: FullCalendar's week start follows first_day_of_week. It is set
// explicitly even for the Sunday default, because FullCalendar's own default
// comes from its locale; the dashboard mini calendar lays its grid out from the
// same preference, so the two views agree.
describe('calendar first day of the week preference', () => {
  it('starts weeks on Sunday by default', async () => {
    const { vm } = await mountPage();

    expect(vm.calendarOptions.firstDay).toBe(0);
  });

  it.each([
    ['1', 1],
    ['6', 6],
  ])('passes first_day_of_week %j to FullCalendar as firstDay %i', async (stored, expected) => {
    const { vm, prefs } = await mountPage();

    prefs.preferences = { ...prefs.preferences, [PREF_FIRST_DAY_OF_WEEK]: stored };
    await nextTick();

    expect(vm.calendarOptions.firstDay).toBe(expected);
  });
});

// SCOPE (#170): task lists (`kind: 'tasks'`) arrive in the calendar store next
// to the calendars. The page hands the sidebar `calendarOptions`, which is built
// on eventCalendars, so the Calendar section never lists a task list; a mixed
// (`both`) calendar stays, it holds events too.
describe('calendar sidebar never lists a task list (#170)', () => {
  function cal(id: number, extra: Partial<Calendar>): Calendar {
    return {
      id: String(id),
      uuid: `cal-uuid-${id}`,
      path: `${id}.ics`,
      name: `Cal ${id}`,
      color: '#123456',
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
      ...extra,
    };
  }

  it('hands the sidebar event, mixed, shared and subscribed calendars but no task list', async () => {
    const pinia = createTestingPinia({ stubActions: true });
    const store = useCalendarStore();
    store.calendars = [
      cal(1, { name: 'Personal', kind: 'events' }),
      cal(2, { name: 'Tasks', kind: 'tasks' }),
      cal(3, { name: 'Old mixed', kind: 'both' }),
      cal(4, { name: 'Team tasks', kind: 'tasks', shared: true, permission: 'read-write' }),
      cal(5, { name: 'Team', kind: 'events', shared: true, permission: 'read-only' }),
      cal(6, { name: 'Holidays', kind: 'both', subscribed: true }),
    ];
    store.visibleCalendarIds = new Set(['1', '2', '3', '4', '5', '6']);

    const wrapper = mount(CalendarPage, { shallow: true, global: { plugins: [pinia] } });
    await nextTick();

    const listed = wrapper.findComponent(CalendarSidebar).props('calendars') as Calendar[];
    // REVERT PROOF: with calendarOptions built on `calendars`, "Tasks" and
    // "Team tasks" show up in the sidebar.
    expect(listed.map((c) => c.name)).toEqual(['Personal', 'Old mixed', 'Team', 'Holidays']);
  });
});

// SCOPE (#315): FullCalendar drops the end of an event moved into or out of the
// all-day row. Sending start as the end stored an event of no length.
describe('dragging between the all-day row and the time grid (#315)', () => {
  const at = (day: number, hour = 0) => new Date(2026, 1, day, hour);
  async function drop(allDay: boolean, start: Date, recurrenceId?: string) {
    const { vm, store } = await mountPage();
    const revert = vi.fn();
    const handler = vm.calendarOptions.eventDrop as (arg: unknown) => Promise<void>;
    await handler({
      event: { start, end: null, allDay, extendedProps: { eventId: 'e', calendarId: 1, recurrenceId } },
      oldEvent: { allDay: !allDay },
      revert,
    });
    return { update: store.updateEventTime, revert };
  }

  it('makes a timed event all-day for one day', async () => {
    const { update } = await drop(true, at(9));
    expect(update).toHaveBeenCalledWith('e', '1', at(9), at(10), true, undefined, undefined);
  });

  it('makes an all-day event timed with the default duration', async () => {
    const { update } = await drop(false, at(9, 14));
    expect(update).toHaveBeenCalledWith('e', '1', at(9, 14), at(9, 15), false, undefined, undefined);
  });

  it('refuses it for one occurrence of a series, which cannot change its kind', async () => {
    const { update, revert } = await drop(true, at(9), '20260209T110000Z');
    expect(update).not.toHaveBeenCalled();
    expect(revert).toHaveBeenCalled();
  });
});

// SCOPE (#254): the generated Birthdays calendar is listed under "My Calendars"
// but the server refuses every event write and every share with people.
describe('the generated Birthdays calendar (#254)', () => {
  function cal(id: string, extra: Partial<Calendar> = {}): Calendar {
    return {
      id, uuid: `cal-uuid-${id}`, path: `${id}.ics`, name: `Cal ${id}`, color: '#123456', kind: 'events',
      created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z', ...extra,
    };
  }
  const event = (id: string, calendarId: number) => ({
    id, calendar_id: calendarId, summary: id, start: '2026-07-31T00:00:00Z', end: '2026-08-01T00:00:00Z', all_day: true,
  }) as unknown as CalendarEvent;

  it('does not let its events be dragged, unlike those of an own calendar', async () => {
    const { vm, store } = await mountPage();
    store.calendars = [cal('1'), cal('2', { generated: true })];
    store.visibleCalendarIds = new Set(['1', '2']);
    store.events = [event('mine', 1), event('birthday', 2)];
    await nextTick();

    const editable = (vm.calendarOptions.events as { title: string; editable: boolean }[])
      .map((e) => [e.title, e.editable]);
    expect(editable).toEqual([['mine', true], ['birthday', false]]);
  });

  it.each<[string, Partial<Calendar>, boolean]>([
    ['an own calendar', {}, true],
    ['a read-write share', { shared: true, permission: 'read-write' }, true],
    ['a read-only share', { shared: true, permission: 'read' }, false],
    ['a subscribed calendar', { subscribed: true }, false],
    ['the Birthdays calendar', { generated: true }, false],
  ])('offers editing an event of %s only where the server takes it', async (_name, extra, editable) => {
    const { wrapper, vm, store } = await mountPage();
    store.calendars = [cal('2', extra)];
    store.events = [event('e', 2)];

    const click = vm.calendarOptions.eventClick as (arg: unknown) => void;
    click({ event: { extendedProps: { eventId: 'e' } } });
    await nextTick();

    expect(wrapper.getComponent(EventDetailDialog).props()).toMatchObject({ visible: true, editable });
  });

  it('opens the share dialog with the public link only', async () => {
    const { wrapper, store } = await mountPage();
    store.calendars = [cal('1'), cal('2', { generated: true })];
    const dialog = () => wrapper.getComponent(ShareDialog).props();

    wrapper.getComponent(CalendarSidebar).vm.$emit('share-calendar', { ...store.calendars[1]!, visible: true });
    await nextTick();
    expect(dialog()).toMatchObject({ visible: true, resourceUuid: 'cal-uuid-2', publicLinkOnly: true });

    wrapper.getComponent(CalendarSidebar).vm.$emit('share-calendar', { ...store.calendars[0]!, visible: true });
    await nextTick();
    expect(dialog()).toMatchObject({ resourceUuid: 'cal-uuid-1', publicLinkOnly: false });
  });
});
