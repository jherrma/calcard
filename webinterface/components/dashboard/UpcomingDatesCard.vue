<template>
  <DashboardWidgetCard
    title="Birthdays & Dates"
    icon="pi pi-gift"
    :badge="showSkeleton ? null : dates.length"
  >
    <template #actions>
      <button
        type="button"
        class="text-xs font-medium text-primary-600 dark:text-primary-400 hover:underline"
        @click="$emit('view-all')"
      >
        Contacts
      </button>
    </template>

    <p v-if="failed" role="alert" class="text-sm text-amber-600 dark:text-amber-400">
      Could not load upcoming dates. Try refreshing.
    </p>
    <CommonSkeletonList v-if="showSkeleton" :count="3" />

    <div v-else-if="!failed && dates.length === 0" class="flex flex-col items-center gap-2 py-8 text-center">
      <i class="pi pi-gift text-3xl text-surface-300 dark:text-surface-600" />
      <p class="text-sm text-surface-600 dark:text-surface-400">No birthdays or dates in the next {{ days }} days</p>
    </div>

    <ul v-else-if="dates.length" class="space-y-0.5">
      <!-- The index is part of the key: a contact may have two dates with the
           same label on the same day. -->
      <li v-for="(d, i) in dates" :key="`${d.contact_id}|${d.label}|${d.next_occurrence}|${i}`">
        <button
          type="button"
          class="w-full flex items-center gap-3 px-2 py-2 rounded-xl text-left hover:bg-surface-100 dark:hover:bg-surface-800 transition-colors"
          @click="$emit('select', d)"
        >
          <i
            :class="[d.kind === 'birthday' ? 'pi pi-gift' : 'pi pi-heart', 'text-sm text-primary-500 flex-shrink-0']"
            aria-hidden="true"
          />
          <span class="flex-1 min-w-0">
            <span class="block text-sm font-medium text-surface-900 dark:text-surface-100 truncate">
              {{ d.name || 'Unnamed contact' }}
            </span>
            <span class="block text-xs text-surface-500 dark:text-surface-400 truncate">
              {{ contactDateDetail(d) }} · {{ contactDateShort(d.next_occurrence) }}
            </span>
          </span>
          <span
            class="text-xs font-medium whitespace-nowrap flex-shrink-0"
            :class="d.days_until <= 1 ? 'text-primary-600 dark:text-primary-400' : 'text-surface-500 dark:text-surface-400'"
          >
            {{ contactDateRelative(d.days_until) }}
          </span>
        </button>
      </li>
    </ul>
  </DashboardWidgetCard>
</template>

<script setup lang="ts">
// Upcoming birthdays, anniversaries and other contact dates (#254), from
// GET /api/v1/contact-dates/upcoming. The server sorts by days until and
// computes the age (null without a year), so this card only renders.
import type { UpcomingContactDate } from '~/types/contacts';

const props = defineProps<{
  dates: UpcomingContactDate[];
  days: number;
  failed?: boolean;
  loading?: boolean;
}>();

defineEmits<{
  select: [date: UpcomingContactDate];
  'view-all': [];
}>();

const showSkeleton = computed(() => props.loading && props.dates.length === 0);
</script>
