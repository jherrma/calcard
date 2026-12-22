<template>
  <form class="flex flex-col gap-4" @submit.prevent="handleSubmit">
    <!-- Title -->
    <div class="flex flex-col gap-1">
      <label for="event-title" class="text-sm font-medium text-surface-700 dark:text-surface-300">Title</label>
      <InputText
        id="event-title"
        v-model="form.summary"
        placeholder="Add title"
        :invalid="!!errors.summary"
      />
      <small v-if="errors.summary" class="text-red-500">{{ errors.summary }}</small>
    </div>

    <!-- Calendar selector -->
    <div class="flex flex-col gap-1">
      <label for="event-calendar" class="text-sm font-medium text-surface-700 dark:text-surface-300">Calendar</label>
      <Select
        id="event-calendar"
        v-model="form.calendar_id"
        :options="calendarSelectOptions"
        option-label="name"
        option-value="id"
        placeholder="Select calendar"
        :invalid="!!errors.calendar_id"
      >
        <template #option="{ option }">
          <div class="flex items-center gap-2">
            <span class="w-3 h-3 rounded-full flex-shrink-0" :style="{ backgroundColor: option.color }" />
            <span>{{ option.name }}</span>
          </div>
        </template>
        <template #value="{ value }">
          <div v-if="value" class="flex items-center gap-2">
            <span
              class="w-3 h-3 rounded-full flex-shrink-0"
              :style="{ backgroundColor: getCalendarColor(value) }"
            />
            <span>{{ getCalendarName(value) }}</span>
          </div>
          <span v-else class="text-surface-500 dark:text-surface-400">Select calendar</span>
        </template>
      </Select>
      <small v-if="errors.calendar_id" class="text-red-500">{{ errors.calendar_id }}</small>
    </div>

    <!-- All day toggle -->
    <div class="flex items-center gap-3">
      <InputSwitch v-model="form.all_day" input-id="event-allday" />
      <label for="event-allday" class="text-sm text-surface-700 dark:text-surface-300 cursor-pointer">All day</label>
    </div>

    <!-- Start date/time -->
    <div class="flex flex-col gap-1">
      <label for="event-start" class="text-sm font-medium text-surface-700 dark:text-surface-300">Start</label>
      <DatePicker
        id="event-start"
        ref="startPicker"
        v-model="form.start"
        :show-time="!form.all_day"
        :show-seconds="false"
        :hour-format="hourFormat"
        :date-format="DATE_FIELD_FORMAT"
        :invalid="!!errors.start"
        @input="applyTypedDateTime($event, 'start')"
        @keydown.enter="guardTypedDateTime($event, 'start')"
        @blur="checkTypedDateOnBlur($event, 'start')"
        @date-select="clearIncompleteDate('start')"
      />
      <small v-if="errors.start" class="text-red-500">{{ errors.start }}</small>
    </div>

    <!-- End date/time -->
    <div class="flex flex-col gap-1">
      <label for="event-end" class="text-sm font-medium text-surface-700 dark:text-surface-300">{{ form.all_day ? 'Last day' : 'End' }}</label>
      <DatePicker
        id="event-end"
        ref="endPicker"
        v-model="form.end"
        :show-time="!form.all_day"
        :show-seconds="false"
        :hour-format="hourFormat"
        :date-format="DATE_FIELD_FORMAT"
        :invalid="!!errors.end"
        @input="applyTypedDateTime($event, 'end')"
        @keydown.enter="guardTypedDateTime($event, 'end')"
        @blur="checkTypedDateOnBlur($event, 'end')"
        @date-select="clearIncompleteDate('end')"
      />
      <small v-if="errors.end" class="text-red-500">{{ errors.end }}</small>
    </div>

    <!-- Timezone -->
    <div class="flex flex-col gap-1">
      <label for="event-timezone" class="text-sm font-medium text-surface-700 dark:text-surface-300">Timezone</label>
      <Select
        id="event-timezone"
        v-model="form.timezone"
        :options="timezones"
        filter
        placeholder="Select timezone"
      />
    </div>

    <!-- Location -->
    <div class="flex flex-col gap-1">
      <label for="event-location" class="text-sm font-medium text-surface-700 dark:text-surface-300">Location</label>
      <InputText
        id="event-location"
        v-model="form.location"
        placeholder="Add location"
      />
    </div>

    <!-- Description -->
    <div class="flex flex-col gap-1">
      <label for="event-description" class="text-sm font-medium text-surface-700 dark:text-surface-300">Description</label>
      <Textarea
        id="event-description"
        v-model="form.description"
        rows="3"
        placeholder="Add description"
        auto-resize
      />
    </div>

    <!-- Reminders: only for calendars the user owns (a shared event's alarms ring for the owner and every sharee) -->
    <div v-if="showReminders" class="flex flex-col gap-1" data-test="reminders-block">
      <span id="event-reminders-label" class="text-sm font-medium text-surface-700 dark:text-surface-300">Reminders</span>
      <CommonReminderField v-model="reminders" :all-day="form.all_day" />
    </div>

    <!-- Recurrence -->
    <div class="flex flex-col gap-3">
      <div class="flex items-center gap-3">
        <InputSwitch v-model="enableRecurrence" input-id="event-recurrence" />
        <label for="event-recurrence" class="text-sm text-surface-700 dark:text-surface-300 cursor-pointer">Repeat</label>
      </div>

      <div v-if="enableRecurrence" class="flex flex-col gap-3 pl-4 border-l-2 border-surface-200 dark:border-surface-700">
        <!-- Frequency -->
        <div class="flex flex-col gap-1">
          <label class="text-sm font-medium text-surface-700 dark:text-surface-300">Frequency</label>
          <Select
            v-model="recurrence.frequency"
            :options="frequencyOptions"
            option-label="label"
            option-value="value"
          />
        </div>

        <!-- Interval -->
        <div class="flex items-center gap-2">
          <label class="text-sm text-surface-700 dark:text-surface-300">Every</label>
          <InputNumber v-model="recurrence.interval" :min="1" :max="99" class="w-20" />
          <span class="text-sm text-surface-600 dark:text-surface-400">{{ intervalLabel }}</span>
        </div>

        <!-- Weekly day selection -->
        <div v-if="recurrence.frequency === 'WEEKLY'" class="flex flex-col gap-1">
          <label class="text-sm font-medium text-surface-700 dark:text-surface-300">On days</label>
          <div class="flex gap-1 flex-wrap">
            <ToggleButton
              v-for="day in weekDays"
              :key="day.value"
              :model-value="recurrence.by_day.includes(day.value)"
              :on-label="day.label"
              :off-label="day.label"
              class="!min-w-[3rem]"
              @update:model-value="toggleDay(day.value)"
            />
          </div>
        </div>

        <!-- End condition -->
        <div class="flex flex-col gap-2">
          <label class="text-sm font-medium text-surface-700 dark:text-surface-300">Ends</label>
          <div class="flex flex-col gap-2">
            <div class="flex items-center gap-2">
              <RadioButton v-model="recurrenceEnd" input-id="rec-never" value="never" />
              <label for="rec-never" class="text-sm text-surface-700 dark:text-surface-300 cursor-pointer">Never</label>
            </div>
            <div class="flex items-center gap-2">
              <RadioButton v-model="recurrenceEnd" input-id="rec-count" value="count" />
              <label for="rec-count" class="text-sm text-surface-700 dark:text-surface-300 cursor-pointer">After</label>
              <InputNumber
                v-model="recurrence.count"
                :min="1"
                :max="999"
                :disabled="recurrenceEnd !== 'count'"
                class="w-24"
              />
              <span class="text-sm text-surface-600 dark:text-surface-400">occurrences</span>
            </div>
            <div class="flex items-center gap-2">
              <RadioButton v-model="recurrenceEnd" input-id="rec-until" value="until" />
              <label for="rec-until" class="text-sm text-surface-700 dark:text-surface-300 cursor-pointer">On</label>
              <DatePicker
                ref="untilPicker"
                v-model="recurrenceUntilDate"
                :disabled="recurrenceEnd !== 'until'"
                date-format="yy-mm-dd"
                class="w-40"
              />
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Actions -->
    <div class="flex justify-end gap-2 pt-2">
      <Button label="Cancel" text @click="$emit('cancel')" />
      <Button type="submit" label="Save" :loading="isSubmitting" />
    </div>
  </form>
</template>

<script setup lang="ts">
import type { CalendarEvent, EventFormData, Reminder, RecurrenceRule } from '~/types/calendar';
import type { DateFieldPicker, DateOnlyPicker, DatePickerPopup } from '~/utils/dateFieldInput';
import { useCalendarStore, toRFC3339 } from '~/stores/calendars';
import { usePreferencesStore } from '~/stores/preferences';

const props = withDefaults(defineProps<{
  event?: CalendarEvent;
  initialStart?: Date;
  initialEnd?: Date;
  initialAllDay?: boolean;
  isSubmitting?: boolean;
}>(), {
  // Vue casts an ABSENT Boolean prop to false, which would silently turn the
  // "?? defaultAllDay preference" fallback below into dead code. Declaring an
  // explicit `undefined` default opts out of that cast, so "the parent said
  // nothing" stays distinguishable from "the parent said false".
  initialAllDay: undefined,
});

const emit = defineEmits<{
  submit: [data: EventFormData];
  cancel: [];
}>();

const calendarStore = useCalendarStore();
const preferencesStore = usePreferencesStore();

const timezones = computed(() => {
  try {
    return Intl.supportedValuesOf('timeZone');
  } catch {
    return ['UTC'];
  }
});

const frequencyOptions = [
  { label: 'Daily', value: 'DAILY' },
  { label: 'Weekly', value: 'WEEKLY' },
  { label: 'Monthly', value: 'MONTHLY' },
  { label: 'Yearly', value: 'YEARLY' },
];

// Indexed by Date.getDay() (0 = Sunday) so the chips can be laid out from the
// user's first day of the week, like the calendar grid. Display order only: the
// RRULE's BYDAY keeps the order the days were picked in, and no WKST is written.
const WEEKDAY_CHIPS = [
  { label: 'Su', value: 'SU' },
  { label: 'Mo', value: 'MO' },
  { label: 'Tu', value: 'TU' },
  { label: 'We', value: 'WE' },
  { label: 'Th', value: 'TH' },
  { label: 'Fr', value: 'FR' },
  { label: 'Sa', value: 'SA' },
];

const weekDays = computed(() =>
  orderedWeekdays(preferencesStore.firstDayOfWeek).map((weekday) => WEEKDAY_CHIPS[weekday]!)
);

const intervalLabel = computed(() => {
  const labels: Record<string, string> = {
    DAILY: 'day(s)',
    WEEKLY: 'week(s)',
    MONTHLY: 'month(s)',
    YEARLY: 'year(s)',
  };
  return labels[recurrence.frequency] || '';
});

// Form state
const HOUR_MS = 60 * 60 * 1000;
const MINUTE_MS = 60 * 1000;

// The user's configured default event length, in ms. Read as a
// computed so a preference saved in another tab is picked up without a reload;
// the initial form values below still snapshot it at setup time, which is why the
// calendar page loads preferences before any create dialog can open.
const durationMs = computed(() => preferencesStore.defaultEventDuration * MINUTE_MS);

// DatePicker wants the string '12' / '24', not the '12h' / '24h' we persist.
const hourFormat = computed(() => (preferencesStore.timeFormat === '12h' ? '12' : '24'));

const defaultStart = () => {
  if (props.initialStart) return new Date(props.initialStart);
  if (props.event) return new Date(props.event.start);
  const d = new Date();
  d.setMinutes(0, 0, 0);
  return new Date(d.getTime() + HOUR_MS);
};

const defaultEnd = () => {
  if (props.initialEnd) return new Date(props.initialEnd);
  if (props.event) return new Date(props.event.end);
  return new Date(defaultStart().getTime() + durationMs.value);
};

// Editing keeps the event's own flag; a drag-selection in the grid (initialAllDay)
// beats the preference because the user just expressed an explicit intent.
const defaultAllDay = props.event?.all_day ?? props.initialAllDay ?? preferencesStore.defaultAllDay;

// While all-day, form.start is a day and form.end the LAST day, as the user
// reads it. The API's end is the day after (#315): handleSubmit adds it back.
const defaultRange = () => {
  const start = defaultStart();
  const end = defaultEnd();
  if (!defaultAllDay) return { start, end };
  // A new event without a selected range is one day, however long the default duration.
  const picked = props.event || props.initialEnd;
  return { start: localDay(start), end: picked ? lastAllDay(start, end) : localDay(start) };
};

const defaultCalendarId = () => {
  if (props.event) return String(props.event.calendar_id);
  const first = calendarStore.writableCalendars[0];
  return first ? String(first.id) : '';
};

const browserTimezone = Intl.DateTimeFormat().resolvedOptions().timeZone;

const form = reactive({
  summary: props.event?.summary || '',
  description: props.event?.description || '',
  location: props.event?.location || '',
  calendar_id: defaultCalendarId(),
  all_day: defaultAllDay,
  ...defaultRange(),
  timezone: browserTimezone,
});

// When toggling all-day off, set start to the last full hour; when toggling it
// on, keep the days the event touches
watch(() => form.all_day, (newVal, oldVal) => {
  if (newVal && form.start && form.end) {
    form.end = lastAllDay(form.start, form.end);
    form.start = localDay(form.start);
  }
  if (oldVal && !newVal) {
    const now = new Date();
    const start = new Date(form.start);
    start.setHours(now.getHours(), 0, 0, 0);
    form.start = start;
    form.end = new Date(start.getTime() + durationMs.value);
  }
});

// When start time changes, set end to start + the configured default duration
// Watch the timestamp value to detect in-place Date mutations from DatePicker
const isEditing = !!props.event;
watch(() => form.start?.getTime(), (newTime, oldTime) => {
  if (!isEditing && newTime && newTime !== oldTime && !form.all_day) {
    form.end = new Date(newTime + durationMs.value);
  }
});

// Reminders (#169): the event's own list as the API answered it, editable or not. Switching all-day <-> timed
// maps the editable relative ones to the other mode's preset; `reminders` is sent only when the editable set changed.
const initialReminders: Reminder[] = [...(props.event?.reminders ?? [])];
const reminders = ref<Reminder[]>(normalizeReminders(initialReminders));

watch(() => form.all_day, (allDay) => {
  reminders.value = mapReminderMode(reminders.value, allDay);
});

const showReminders = computed(() =>
  calendarStore.ownedCalendars.some((c) => String(c.id) === String(form.calendar_id)),
);

// Recurrence state
const enableRecurrence = ref(!!props.event?.recurrence);
const recurrence = reactive({
  frequency: props.event?.recurrence?.frequency || 'WEEKLY',
  interval: props.event?.recurrence?.interval || 1,
  by_day: [...(props.event?.recurrence?.by_day || [])],
  count: props.event?.recurrence?.count || 10,
});
const recurrenceEnd = ref<'never' | 'count' | 'until'>(
  props.event?.recurrence?.count ? 'count' : props.event?.recurrence?.until ? 'until' : 'never'
);
const recurrenceUntilDate = ref<Date | null>(
  props.event?.recurrence?.until ? new Date(props.event.recurrence.until) : null
);

const toggleDay = (day: string) => {
  const idx = recurrence.by_day.indexOf(day);
  if (idx === -1) {
    recurrence.by_day.push(day);
  } else {
    recurrence.by_day.splice(idx, 1);
  }
};

// Validation
const errors = reactive<Record<string, string>>({});

type DateField = 'start' | 'end';

// The text typed into Start or End while it is not a date, else null. When the
// field loses the focus PrimeVue puts the previous value back into it (the
// popup's closing re-render may do so even before the blur), so the field text
// can no longer tell: remember the typed text here, so that blur, Save and
// Enter refuse the form instead of saving the old date without a word. This
// holds for the all-day fields too, which show a date only (`YYYY-MM-DD`).
const incompleteText = reactive<Record<DateField, string | null>>({ start: null, end: null });

const isIncomplete = (text: string) => isIncompleteDateText(text, hourFormat.value, form.all_day);
const formatError = () => dateFieldFormatError(hourFormat.value, form.all_day);

// PrimeVue's DatePicker (4.5.5) never commits a typed value in 24-hour format:
// with the time shown its parser reads `ampm.toLowerCase()` although no AM/PM
// is in the text, throws and swallows the error. The field then shows the typed
// date while the form still holds the old one, so commit the text here. With a
// date only (all-day) the picker's own parser commits a complete date; here
// the typed text is only remembered while it is not one.
const applyTypedDateTime = (event: Event, field: DateField) => {
  const text = (event.target as HTMLInputElement).value;
  incompleteText[field] = isIncomplete(text) ? text : null;
  if (incompleteText[field] !== null || text.trim() === '') return;

  if (!form.all_day) {
    const parsed = parseTypedDateTime(text, hourFormat.value);
    if (parsed) form[field] = parsed;
  }
  delete errors[field];
};

const rejectIncompleteDate = (text: string, field: DateField): boolean => {
  if (!isIncomplete(text)) return false;

  incompleteText[field] = text;
  errors[field] = formatError();
  return true;
};

// Enter submits the form. While the field holds text that is not a date, that
// would silently save the previous value instead of what was typed.
const guardTypedDateTime = (event: Event, field: DateField) => {
  if (rejectIncompleteDate((event.target as HTMLInputElement).value, field)) {
    event.preventDefault();
  }
};

// Leaving a field whose typed text is not a date shows the error, and puts the
// typed text back once the picker has replaced it with the previous value, so
// the error names what is in the field.
const checkTypedDateOnBlur = (event: { originalEvent?: Event; value?: unknown }, field: DateField) => {
  const text = incompleteText[field] ?? (typeof event.value === 'string' ? event.value : '');
  if (!rejectIncompleteDate(text, field)) return;

  const input = event.originalEvent?.target;
  if (input instanceof HTMLInputElement) {
    nextTick(() => {
      if (incompleteText[field] === text) input.value = text;
    });
  }
};

// A day picked in the popup, or switching all-day, replaces the typed text.
const clearIncompleteDate = (field: DateField) => {
  if (incompleteText[field] === null) return;

  incompleteText[field] = null;
  delete errors[field];
};

watch(() => form.all_day, () => {
  clearIncompleteDate('start');
  clearIncompleteDate('end');
});

// So does any new value the field did not get from typing: a new event's End
// following its Start, switching all-day off, the popup's time controls. The
// picker then shows the new value in the field. Typed text changes the value
// only once it is complete, when there is nothing to forget.
watch(() => form.start?.getTime(), () => clearIncompleteDate('start'));
watch(() => form.end?.getTime(), () => clearIncompleteDate('end'));

// While a date field is focused, its picker's popup must not take the focus.
// A field commits complete typed text only: a full-width date, with a time
// when it shows one, on either clock.
// Every popup closes on a click outside it, even one right after it opened.
const startPicker = ref<DateFieldPicker & DateOnlyPicker & DatePickerPopup>();
const endPicker = ref<DateFieldPicker & DateOnlyPicker & DatePickerPopup>();
const untilPicker = ref<DatePickerPopup>();

onMounted(() => {
  keepFocusInTheField(startPicker.value);
  keepFocusInTheField(endPicker.value);
  commitCompleteDatesOnly(startPicker.value);
  commitCompleteDatesOnly(endPicker.value);
  closeOnOutsideClickAtOnce(startPicker.value);
  closeOnOutsideClickAtOnce(endPicker.value);
});

// The Repeat section, and with it the "until" picker, comes and goes.
watch(untilPicker, (picker) => closeOnOutsideClickAtOnce(picker));

const validate = (): boolean => {
  // Clear previous errors
  Object.keys(errors).forEach(k => delete errors[k]);

  if (!form.summary.trim()) {
    errors.summary = 'Title is required';
  }
  if (!form.calendar_id) {
    errors.calendar_id = 'Please select a calendar';
  }
  if (!form.start) {
    errors.start = 'Start date is required';
  }
  if (!form.end) {
    errors.end = 'End date is required';
  }
  if (form.start && form.end) {
    if (form.all_day) {
      if (localDay(form.end) < localDay(form.start)) errors.end = 'The last day must not be before the start';
    } else if (form.start >= form.end) {
      errors.end = 'End must be after start';
    }
  }
  // Text that is not a date: the form still holds the previous date, which
  // must not be saved in its place (the same error as on Enter and blur).
  for (const field of ['start', 'end'] as const) {
    if (incompleteText[field] !== null) errors[field] = formatError();
  }

  return Object.keys(errors).length === 0;
};

const handleSubmit = () => {
  if (!validate()) return;

  let recurrenceData: RecurrenceRule | undefined;
  if (enableRecurrence.value) {
    recurrenceData = {
      frequency: recurrence.frequency,
      interval: recurrence.interval,
    };
    if (recurrence.frequency === 'WEEKLY' && recurrence.by_day.length > 0) {
      recurrenceData.by_day = [...recurrence.by_day];
    }
    if (recurrenceEnd.value === 'count') {
      recurrenceData.count = recurrence.count;
    } else if (recurrenceEnd.value === 'until' && recurrenceUntilDate.value) {
      recurrenceData.until = toRFC3339(recurrenceUntilDate.value);
    }
  }

  emit('submit', {
    summary: form.summary.trim(),
    description: form.description,
    location: form.location,
    calendar_id: form.calendar_id,
    all_day: form.all_day,
    start: form.all_day ? localDay(form.start) : form.start,
    end: form.all_day ? localDay(form.end, 1) : form.end,
    // The days are midnights on this browser's clock; read in another zone they
    // could be the day before.
    timezone: form.all_day ? browserTimezone : form.timezone,
    recurrence: recurrenceData,
    ...(showReminders.value && remindersChanged(initialReminders, reminders.value)
      ? { reminders: toReminderInputs(reminders.value) }
      : {}),
  });
};

// Helper functions
// Calendar.id is a number at runtime (typed as string), so build the Select
// options with stringified ids to keep option-value matching consistent.
const calendarSelectOptions = computed(() =>
  calendarStore.writableCalendars.map(c => ({ ...c, id: String(c.id) })),
);

const getCalendarColor = (id: string) => {
  const cal = calendarStore.calendars.find(c => String(c.id) === String(id));
  return cal?.color || '#3b82f6';
};

const getCalendarName = (id: string) => {
  const cal = calendarStore.calendars.find(c => String(c.id) === String(id));
  return cal?.name || '';
};
</script>
