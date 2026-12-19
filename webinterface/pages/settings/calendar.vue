<template>
  <div>
    <h2 class="text-2xl font-bold text-surface-900 dark:text-surface-0 mb-6">Calendar</h2>

    <CommonLoadingSpinner v-if="loading" />

    <div
      v-else
      class="bg-surface-0 dark:bg-surface-900 rounded-xl border border-surface-200 dark:border-surface-800 p-6"
    >
      <form class="space-y-6" @submit.prevent="handleSave">
        <!-- Default event duration -->
        <div class="flex flex-col gap-2">
          <label for="pref-duration" class="text-sm font-medium text-surface-700 dark:text-surface-300">
            Default event duration
          </label>
          <Select
            id="pref-duration"
            v-model="form.duration"
            :options="durationOptions"
            option-label="label"
            option-value="value"
            class="w-full sm:w-64"
          />
          <small class="text-surface-500 dark:text-surface-400">How long a new event lasts when you create one.</small>
        </div>

        <!-- Default all-day -->
        <div class="flex flex-col gap-2">
          <div class="flex items-center gap-3">
            <InputSwitch v-model="form.allDay" input-id="pref-all-day" />
            <label for="pref-all-day" class="text-sm font-medium text-surface-700 dark:text-surface-300 cursor-pointer">
              Create new events as all-day
            </label>
          </div>
          <small class="text-surface-500 dark:text-surface-400">
            New events start with the all-day switch on. Dragging a time range in the week view still wins.
          </small>
        </div>

        <!-- Time format -->
        <div class="flex flex-col gap-2">
          <label id="pref-time-format-label" class="text-sm font-medium text-surface-700 dark:text-surface-300">
            Time format
          </label>
          <SelectButton
            v-model="form.timeFormat"
            :options="timeFormatOptions"
            option-label="label"
            option-value="value"
            :allow-empty="false"
            aria-labelledby="pref-time-format-label"
          />
          <small class="text-surface-500 dark:text-surface-400">Applies to the calendar grid, event details and the time pickers.</small>
        </div>

        <!-- First day of the week -->
        <div class="flex flex-col gap-2">
          <label id="pref-first-day-label" class="text-sm font-medium text-surface-700 dark:text-surface-300">
            First day of the week
          </label>
          <SelectButton
            v-model="form.firstDayOfWeek"
            :options="firstDayOptions"
            option-label="label"
            option-value="value"
            :allow-empty="false"
            aria-labelledby="pref-first-day-label"
            aria-describedby="pref-first-day-help"
          />
          <small id="pref-first-day-help" class="text-surface-500 dark:text-surface-400">
            The day weeks start on in the calendar, the dashboard mini calendar and the date pickers.
          </small>
        </div>

        <!-- Time zone -->
        <div class="flex flex-col gap-2">
          <label for="pref-timezone" class="text-sm font-medium text-surface-700 dark:text-surface-300">
            Time zone
          </label>
          <Select
            id="pref-timezone"
            v-model="form.timezone"
            :options="timezoneOptions"
            filter
            class="w-full sm:w-80"
            aria-describedby="pref-timezone-help"
          />
          <small id="pref-timezone-help" class="text-surface-500 dark:text-surface-400">
            Used for reminders on all-day events and tasks in your calendars.
          </small>
        </div>

        <!-- Birthdays and contact dates (#254) -->
        <div class="flex flex-col gap-2">
          <label for="pref-birthday-reminder" class="text-sm font-medium text-surface-700 dark:text-surface-300">
            Birthday reminders
          </label>
          <Select
            id="pref-birthday-reminder"
            v-model="form.birthdayReminder"
            :options="reminderOptions"
            option-label="label"
            option-value="value"
            class="w-full sm:w-64"
            aria-describedby="pref-birthday-reminder-help"
          />
          <small id="pref-birthday-reminder-help" class="text-surface-500 dark:text-surface-400">
            The reminder of every event in your Birthdays calendar, in your time zone.
          </small>
        </div>

        <div class="flex flex-col gap-2">
          <label for="pref-contact-date-reminder" class="text-sm font-medium text-surface-700 dark:text-surface-300">
            Reminders for other contact dates
          </label>
          <Select
            id="pref-contact-date-reminder"
            v-model="form.contactDateReminder"
            :options="reminderOptions"
            option-label="label"
            option-value="value"
            class="w-full sm:w-64"
            aria-describedby="pref-contact-date-reminder-help"
          />
          <small id="pref-contact-date-reminder-help" class="text-surface-500 dark:text-surface-400">
            The default for anniversaries and other dates; a date can have its own.
          </small>
        </div>

        <div class="flex items-center gap-3 pt-2">
          <Button
            type="submit"
            label="Save Changes"
            icon="pi pi-check"
            :loading="saving"
            :disabled="!isDirty"
          />
          <Button
            v-if="isDirty"
            type="button"
            label="Reset"
            severity="secondary"
            text
            @click="applyStoreValues"
          />
        </div>
      </form>
    </div>

    <!-- Shared address books in the Birthdays calendar (#254). -->
    <LazySettingsBirthdayCalendarBooks v-if="!loading" class="mt-6" />
  </div>
</template>

<script setup lang="ts">
import type { FirstDayOfWeek, TimeFormat } from '~/types/settings';
import type { ContactDateReminder } from '~/types/contacts';
import {
  usePreferencesStore,
  EVENT_DURATION_OPTIONS,
  CONTACT_REMINDER_OPTIONS,
  PREF_BIRTHDAY_REMINDER,
  PREF_CONTACT_DATE_REMINDER,
  FIRST_DAY_OF_WEEK_OPTIONS,
  PREF_DEFAULT_ALL_DAY,
  PREF_DEFAULT_EVENT_DURATION,
  PREF_FIRST_DAY_OF_WEEK,
  PREF_TIME_FORMAT,
  PREF_TIMEZONE,
} from '~/stores/preferences';

definePageMeta({
  layout: 'settings',
  middleware: 'auth',
});

const preferencesStore = usePreferencesStore();
const toast = useAppToast();

const reminderOptions = CONTACT_REMINDER_OPTIONS;


const loading = ref(true);
const saving = ref(false);

const durationOptions = EVENT_DURATION_OPTIONS;
// Sample times make the difference concrete instead of making the user guess
// what "24-hour" renders as.
const timeFormatOptions: { label: string; value: TimeFormat }[] = [
  { label: '12-hour (1:00 PM)', value: '12h' },
  { label: '24-hour (13:00)', value: '24h' },
];
const firstDayOptions = FIRST_DAY_OF_WEEK_OPTIONS;
const timezoneOptions = Array.from(new Set(['UTC', ...Intl.supportedValuesOf('timeZone')]));

const form = reactive({
  duration: preferencesStore.defaultEventDuration,
  allDay: preferencesStore.defaultAllDay,
  timeFormat: preferencesStore.timeFormat as TimeFormat,
  firstDayOfWeek: preferencesStore.firstDayOfWeek as FirstDayOfWeek,
  timezone: preferencesStore.timezone,
  birthdayReminder: preferencesStore.birthdayReminder as ContactDateReminder,
  contactDateReminder: preferencesStore.contactDateReminder as ContactDateReminder,
});

// The zone the form was loaded with: a change counts only when the user edited it.
const loadedTimezone = ref(preferencesStore.timezone);

const applyStoreValues = () => {
  loadedTimezone.value = preferencesStore.timezone;
  form.duration = preferencesStore.defaultEventDuration;
  form.allDay = preferencesStore.defaultAllDay;
  form.timeFormat = preferencesStore.timeFormat;
  form.firstDayOfWeek = preferencesStore.firstDayOfWeek;
  form.timezone = preferencesStore.timezone;
  form.birthdayReminder = preferencesStore.birthdayReminder;
  form.contactDateReminder = preferencesStore.contactDateReminder;
};

const isDirty = computed(() =>
  form.duration !== preferencesStore.defaultEventDuration
  || form.allDay !== preferencesStore.defaultAllDay
  || form.timeFormat !== preferencesStore.timeFormat
  || form.firstDayOfWeek !== preferencesStore.firstDayOfWeek
  || form.timezone !== loadedTimezone.value
  || form.birthdayReminder !== preferencesStore.birthdayReminder
  || form.contactDateReminder !== preferencesStore.contactDateReminder,
);

const handleSave = async () => {
  saving.value = true;
  const timezoneChanged = form.timezone !== loadedTimezone.value;
  try {
    // Send every key on the page except the time zone, which goes only when the
    // user changed it: the store may still hold its 'UTC' default (a lost race with
    // the set-if-empty PUT of plugins/timezone.client.ts, a failed PUT), and sending
    // that would overwrite the user's real zone. The endpoint upserts, so a full
    // payload also repairs a row left behind by an older build.
    await preferencesStore.updatePreferences({
      [PREF_DEFAULT_EVENT_DURATION]: String(form.duration),
      [PREF_DEFAULT_ALL_DAY]: String(form.allDay),
      [PREF_TIME_FORMAT]: form.timeFormat,
      [PREF_FIRST_DAY_OF_WEEK]: String(form.firstDayOfWeek),
      // Sent only when changed: writing birthday_reminder rebuilds the
      // Birthdays calendar on the server (#254).
      ...(form.birthdayReminder !== preferencesStore.birthdayReminder
        ? { [PREF_BIRTHDAY_REMINDER]: form.birthdayReminder } : {}),
      ...(form.contactDateReminder !== preferencesStore.contactDateReminder
        ? { [PREF_CONTACT_DATE_REMINDER]: form.contactDateReminder } : {}),
      ...(timezoneChanged ? { [PREF_TIMEZONE]: form.timezone } : {}),
    });
    // Re-read from the store: the server response is authoritative.
    applyStoreValues();
    // The server resolves floating and all-day reminders in the user's zone (#169).
    if (timezoneChanged) refreshAlarmsSoon();
    toast.success('Calendar preferences saved');
  } catch (e: any) {
    toast.error(e?.data?.message || 'Failed to save preferences');
  } finally {
    saving.value = false;
  }
};

onMounted(async () => {
  await preferencesStore.ensureLoaded();
  // The set-if-empty PUT of plugins/timezone.client.ts may still be in flight: let it
  // land before the form copies the store, as stores/alarms.ts does.
  try {
    await (useNuxtApp() as unknown as { $timezoneReady?: () => Promise<void> }).$timezoneReady?.();
  } catch { /* a failed PUT leaves the store as it is */ }
  if (preferencesStore.error) {
    toast.error(preferencesStore.error);
  }
  applyStoreValues();
  loading.value = false;
});
</script>
