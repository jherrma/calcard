<template>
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
    <slot />
  </div>
</template>

<script setup lang="ts">
// Day, month and optional year of one date in the contact form: the birthday
// (#309) and the other dates (#274).
const row = defineModel<ContactDateRow>({ required: true });

const MONTHS = [
  'January', 'February', 'March', 'April', 'May', 'June',
  'July', 'August', 'September', 'October', 'November', 'December',
].map((label, i) => ({ label, value: i + 1 }));
</script>
