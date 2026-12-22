<template>
  <fieldset class="flex flex-col gap-3" data-test="contact-dates">
    <legend class="text-sm font-semibold text-surface-700 dark:text-surface-300 mb-1">Other Dates</legend>
    <datalist :id="labelsId">
      <option :value="ANNIVERSARY_LABEL" />
    </datalist>
    <div
      v-for="(row, i) in rows"
      :key="row.key"
      class="flex flex-col gap-2 p-3 rounded-lg border border-surface-200 dark:border-surface-700"
      data-test="contact-date-row"
    >
      <div class="flex items-center gap-2">
        <!-- A datalist, not an editable Select: that one keeps its popup open
             over the day field whatever is typed. -->
        <InputText
          v-model="row.label"
          :list="labelsId"
          autocomplete="off"
          placeholder="Anniversary or your own text"
          aria-label="Label"
          class="flex-1 min-w-0"
        />
        <button
          type="button"
          class="p-2 rounded-lg text-surface-500 dark:text-surface-400 hover:text-red-500"
          aria-label="Remove date"
          @click="rows.splice(i, 1)"
        >
          <i class="pi pi-minus-circle" aria-hidden="true" />
        </button>
      </div>
      <div class="flex items-center gap-2">
        <InputText v-model="row.day" inputmode="numeric" maxlength="2" placeholder="Day" aria-label="Day" class="w-16" />
        <Select
          v-model="row.month"
          :options="MONTHS"
          option-label="label"
          option-value="value"
          placeholder="Month"
          aria-label="Month"
          class="flex-1 min-w-0"
        />
        <InputText
          v-model="row.year"
          inputmode="numeric"
          maxlength="4"
          placeholder="Year (optional)"
          aria-label="Year (optional)"
          class="w-36"
        />
      </div>
      <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
        <label class="flex items-center gap-2 text-sm text-surface-700 dark:text-surface-300">
          <!-- A date without a year always recurs. -->
          <Checkbox
            :model-value="row.yearly || !row.year.trim()"
            binary
            :disabled="!row.year.trim()"
            @update:model-value="row.yearly = $event"
          />
          Every year
        </label>
        <Select
          v-model="row.reminder"
          :options="REMINDERS"
          option-label="label"
          option-value="value"
          aria-label="Reminder"
          class="flex-1 min-w-48"
        />
      </div>
      <small v-if="errors[row.key]" class="text-red-500" role="alert">{{ errors[row.key] }}</small>
    </div>
    <Button
      type="button"
      label="Add Date"
      icon="pi pi-plus"
      text
      size="small"
      @click="rows.push(contactDateRow(++lastKey))"
    />
  </fieldset>
</template>

<script setup lang="ts">
import { CONTACT_REMINDER_OPTIONS } from '~/stores/preferences';

// The contact's dates other than the birthday, in the contact form (#274). The
// rows and their rules are in `utils/contactDates.ts`.
defineProps<{
  /** Error texts by row key. */
  errors: Record<number, string>;
}>();

const rows = defineModel<ContactDateRow[]>({ required: true });

const labelsId = useId();

const MONTHS = [
  'January', 'February', 'March', 'April', 'May', 'June',
  'July', 'August', 'September', 'October', 'November', 'December',
].map((label, i) => ({ label, value: i + 1 }));

const REMINDERS = [{ value: 'default', label: 'Default reminder' }, ...CONTACT_REMINDER_OPTIONS];

// Never reuses the key of a removed row, whose error may still be shown.
let lastKey = Math.max(-1, ...rows.value.map(r => r.key));
</script>
