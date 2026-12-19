import type { FirstDayOfWeek, PreferencesResponse, TimeFormat } from '~/types/settings';
import type { ContactDateReminder } from '~/types/contacts';

/**
 * The values `birthday_reminder` / `contact_date_reminder` accept, in the order
 * the settings page offers them (#254, `AllowedContactReminders` in preference.go).
 */
export const CONTACT_REMINDER_OPTIONS: { value: ContactDateReminder; label: string }[] = [
  { value: 'same_day_0900', label: 'Same day at 09:00' },
  { value: 'same_day_0600', label: 'Same day at 06:00' },
  { value: 'day_before_0900', label: 'The day before at 09:00' },
  { value: 'none', label: 'No reminder' },
];

function reminderOrDefault(stored: string | undefined): ContactDateReminder {
  return CONTACT_REMINDER_OPTIONS.find(o => o.value === stored)?.value ?? 'same_day_0900';
}

// Keys, defaults and allowed values mirror server/internal/domain/user/preference.go.
// The backend rejects anything outside those sets with 400, so the two lists must
// stay in sync (story 103).
export const PREF_DEFAULT_EVENT_DURATION = 'default_event_duration';
export const PREF_DEFAULT_ALL_DAY = 'default_all_day';
export const PREF_TIME_FORMAT = 'time_format';
export const PREF_ACCENT_COLOR = 'accent_color';
export const PREF_FIRST_DAY_OF_WEEK = 'first_day_of_week';
export const PREF_TIMEZONE = 'timezone';
/** When the reminder of a generated birthday event fires (#254). */
export const PREF_BIRTHDAY_REMINDER = 'birthday_reminder';
/** The same for the other contact dates (#254). */
export const PREF_CONTACT_DATE_REMINDER = 'contact_date_reminder';

export const DEFAULT_PREFERENCES: Record<string, string> = {
  [PREF_DEFAULT_EVENT_DURATION]: '60',
  [PREF_DEFAULT_ALL_DAY]: 'false',
  [PREF_TIME_FORMAT]: '24h',
  [PREF_ACCENT_COLOR]: DEFAULT_ACCENT_COLOR,
  [PREF_FIRST_DAY_OF_WEEK]: '0',
  [PREF_TIMEZONE]: 'UTC',
  [PREF_BIRTHDAY_REMINDER]: 'same_day_0900',
  [PREF_CONTACT_DATE_REMINDER]: 'same_day_0900',
};

/**
 * Week starts offered by the settings UI — exactly the set the server accepts
 * (Sunday, Monday, Saturday; `AllowedFirstDaysOfWeek` in preference.go).
 */
export const FIRST_DAY_OF_WEEK_OPTIONS: { label: string; value: FirstDayOfWeek }[] = [
  { label: 'Sunday', value: 0 },
  { label: 'Monday', value: 1 },
  { label: 'Saturday', value: 6 },
];

/** Sunday: what the calendar showed before the setting existed. */
const FALLBACK_FIRST_DAY: FirstDayOfWeek = 0;

/** Durations offered by the settings UI, in minutes. */
export const EVENT_DURATION_OPTIONS: { label: string; value: number }[] = [
  { label: '15 minutes', value: 15 },
  { label: '30 minutes', value: 30 },
  { label: '45 minutes', value: 45 },
  { label: '1 hour', value: 60 },
  { label: '1.5 hours', value: 90 },
  { label: '2 hours', value: 120 },
  { label: '3 hours', value: 180 },
  { label: '4 hours', value: 240 },
  { label: '8 hours', value: 480 },
];

const ALLOWED_DURATIONS = EVENT_DURATION_OPTIONS.map(o => o.value);
const FALLBACK_DURATION = 60;

interface PreferencesState {
  preferences: Record<string, string>;
  isLoaded: boolean;
  isLoading: boolean;
  error: string | null;
}

// Single-flight guard for ensureLoaded(). The calendar page and the settings page
// can both ask on the same tick; without this, two GETs would race to fill the
// same state. Module scope (not state) because a Promise has no business being
// reactive; it is always cleared in the chain's finally.
let inflight: Promise<void> | null = null;

// Bumped by reset() (i.e. on logout). fetchPreferences captures it before its
// await and refuses to write state if it changed meanwhile, so a GET issued for
// the PREVIOUS session can never land in the next one's store.
let generation = 0;

export const usePreferencesStore = defineStore('preferences', {
  state: (): PreferencesState => ({
    // Start from the defaults so anything reading a getter before the fetch
    // resolves (e.g. an EventForm opened very early) still gets sane values.
    preferences: { ...DEFAULT_PREFERENCES },
    isLoaded: false,
    isLoading: false,
    error: null,
  }),

  getters: {
    /** IANA zone of the user (#169). `UTC` until the server stored one. */
    timezone(state: PreferencesState): string {
      return state.preferences[PREF_TIMEZONE] || 'UTC';
    },

    defaultEventDuration(state: PreferencesState): number {
      const parsed = Number.parseInt(state.preferences[PREF_DEFAULT_EVENT_DURATION] ?? '', 10);
      // Fall back rather than trust: a value written by an older build (or edited
      // straight in the DB) must not turn into a nonsense event length.
      return ALLOWED_DURATIONS.includes(parsed) ? parsed : FALLBACK_DURATION;
    },

    defaultAllDay(state: PreferencesState): boolean {
      return state.preferences[PREF_DEFAULT_ALL_DAY] === 'true';
    },

    timeFormat(state: PreferencesState): TimeFormat {
      return state.preferences[PREF_TIME_FORMAT] === '12h' ? '12h' : '24h';
    },

    /**
     * The UI accent (story 046). Falls back rather than trusts, for the same
     * reason `defaultEventDuration` does: the value is interpolated straight
     * into CSS custom properties, and a row written by an older build — or by
     * hand — must not be able to leave the app without a primary colour.
     */
    accentColor(state: PreferencesState): string {
      const stored = state.preferences[PREF_ACCENT_COLOR];
      return isAccentColor(stored) ? stored : DEFAULT_ACCENT_COLOR;
    },

    /**
     * The weekday weeks start on, read by the calendar page (FullCalendar's
     * `firstDay`), the dashboard mini calendar, the recurrence weekday picker
     * and PrimeVue's date pickers, so they all agree. Matched against the exact
     * strings the server stores rather than parsed, so `"01"` or `"3"` fall
     * back to Sunday instead of becoming a week start nothing else offers.
     */
    /** The birthday reminder setting (#254); an unknown stored value reads as the default. */
    birthdayReminder(state: PreferencesState): ContactDateReminder {
      return reminderOrDefault(state.preferences[PREF_BIRTHDAY_REMINDER]);
    },

    /** The default reminder of the other contact dates (#254). */
    contactDateReminder(state: PreferencesState): ContactDateReminder {
      return reminderOrDefault(state.preferences[PREF_CONTACT_DATE_REMINDER]);
    },

    firstDayOfWeek(state: PreferencesState): FirstDayOfWeek {
      const stored = state.preferences[PREF_FIRST_DAY_OF_WEEK];
      const match = FIRST_DAY_OF_WEEK_OPTIONS.find(o => String(o.value) === stored);
      return match ? match.value : FALLBACK_FIRST_DAY;
    },
  },

  actions: {
    async fetchPreferences() {
      const api = useApi();
      const gen = generation;
      this.isLoading = true;
      this.error = null;
      try {
        const data = await api<PreferencesResponse>('/api/v1/users/me/preferences');
        // A reset() (logout) while this was in flight means the response belongs
        // to a session that no longer exists — drop it rather than seed the next
        // user's store with it.
        if (gen !== generation) return;
        // Merge onto the defaults: the server already fills every known key, but
        // a client that is ahead of the server must not end up with holes.
        this.preferences = { ...DEFAULT_PREFERENCES, ...(data?.preferences ?? {}) };
        this.isLoaded = true;
      } catch (e: any) {
        // Still rethrows for a stale generation (the caller asked, so it gets an
        // answer), but the state it would have written is no longer ours.
        if (gen === generation) {
          this.error = e?.data?.message || 'Failed to load preferences';
        }
        throw e;
      } finally {
        if (gen === generation) this.isLoading = false;
      }
    },

    /**
     * Load preferences once per session. Never rejects: preferences are a
     * convenience, so a failed load leaves the defaults in place (with `error`
     * recording why) instead of breaking the calendar page's mount.
     */
    async ensureLoaded() {
      if (this.isLoaded) return;
      if (!inflight) {
        const own: Promise<void> = this.fetchPreferences()
          .catch(() => {})
          .finally(() => {
            // Only clear our own handle: a reset() may already have dropped it
            // and a later caller installed a fresh one for the new session.
            if (inflight === own) inflight = null;
          });
        inflight = own;
      }
      await inflight;
    },

    /**
     * Drop the cached map and the once-per-session latch. Called from
     * authStore.clearAuth(): logout and login are both client-side navigations,
     * so nothing ever reloads the page and Pinia state would otherwise survive
     * into the NEXT user's session — who would then be shown (and, because
     * isDirty compares against the store, be unable to correct) the previous
     * user's settings on /settings/calendar (story 103 review).
     */
    reset() {
      generation++;
      inflight = null;
      this.preferences = { ...DEFAULT_PREFERENCES };
      this.isLoaded = false;
      this.isLoading = false;
      this.error = null;
    },

    /**
     * Adopt a zone the server already stored (the set-if-empty PUT answer,
     * plugins/timezone.client.ts). Local only: no PATCH is issued.
     */
    setTimezone(timezone: string) {
      this.preferences = { ...this.preferences, [PREF_TIMEZONE]: timezone };
    },

    async updatePreferences(prefs: Record<string, string>) {
      const api = useApi();
      const data = await api<PreferencesResponse>('/api/v1/users/me/preferences', {
        method: 'PATCH',
        body: { preferences: prefs },
      });
      // The PATCH response is the full map, so adopt it wholesale rather than
      // patching local state — that keeps a rejected-but-retried key honest.
      this.preferences = { ...DEFAULT_PREFERENCES, ...(data?.preferences ?? {}) };
      this.isLoaded = true;
    },
  },
});
