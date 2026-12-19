<template>
  <DashboardWidgetCard
    title="Upcoming Events"
    icon="pi pi-clock"
    :badge="showSkeleton ? null : events.length"
  >
    <template #actions>
      <button
        type="button"
        class="text-xs font-medium text-primary-600 dark:text-primary-400 hover:underline"
        @click="$emit('view-all')"
      >
        View all
      </button>
    </template>

    <p v-if="failed" role="alert" class="text-sm text-amber-600 dark:text-amber-400">
      Could not load upcoming events. Try refreshing.
    </p>
    <CommonSkeletonList v-if="showSkeleton" :count="4" />

    <div v-else-if="!failed && events.length === 0" class="flex flex-col items-center gap-2 py-8 text-center">
      <i class="pi pi-calendar text-3xl text-surface-300 dark:text-surface-600" />
      <p class="text-sm text-surface-600 dark:text-surface-400">No upcoming events</p>
    </div>

    <ul v-else-if="events.length" class="space-y-0.5">
      <li v-for="item in items" :key="item.key">
        <button
          type="button"
          class="w-full flex items-center gap-3 px-2 py-2 rounded-xl text-left hover:bg-surface-100 dark:hover:bg-surface-800 transition-colors"
          @click="$emit('select', item.event)"
        >
          <span
            class="w-1.5 h-9 rounded-full flex-shrink-0"
            :style="{ backgroundColor: item.color }"
          />
          <span class="flex-1 min-w-0">
            <span class="block text-sm font-medium text-surface-900 dark:text-surface-100 truncate">
              {{ item.title }}
            </span>
            <span class="block text-xs text-surface-500 dark:text-surface-400 truncate">
              {{ item.when }} · {{ item.event.calendar_name }}
            </span>
          </span>
          <span
            class="text-xs font-medium whitespace-nowrap flex-shrink-0"
            :class="item.isNear
              ? 'text-primary-600 dark:text-primary-400'
              : 'text-surface-500 dark:text-surface-400'"
          >
            {{ item.relative }}
          </span>
        </button>
      </li>
    </ul>
  </DashboardWidgetCard>
</template>

<script setup lang="ts">
import type { CalendarEvent } from '~/types/calendar';
import type { UpcomingEvent } from '~/stores/dashboard';

const props = defineProps<{
  events: UpcomingEvent[];
  failed?: boolean;
  /** Dashboard clock in epoch ms — drives the Today/Tomorrow labels. */
  now: number;
  loading?: boolean;
}>();

defineEmits<{
  select: [event: CalendarEvent];
  'view-all': [];
}>();

// Only skeleton on a first load; a background refresh keeps the current list
// visible instead of flashing placeholders every five minutes.
const showSkeleton = computed(() => props.loading && props.events.length === 0);

const items = computed(() =>
  props.events.map((event) => {
    const start = new Date(event.start);
    const relative = relativeDayLabel(start, new Date(props.now));
    return {
      // Recurring occurrences share the backend id, so include the occurrence
      // marker in the v-for key (same reason as the calendar page's composite id).
      key: `${event.id}|${event.recurrence_id ?? ''}|${event.start}`,
      event,
      title: event.summary || '(No title)',
      color: event.calendar_color || '#3b82f6',
      relative,
      isNear: relative === 'Today' || relative === 'Tomorrow',
      when: describeWhen(event, start),
    };
  })
);

function describeWhen(event: CalendarEvent, start: Date): string {
  const date = start.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' });
  if (event.all_day) return `${date} · All day`;
  const end = new Date(event.end);
  const times = Number.isNaN(end.getTime()) || end.getTime() <= start.getTime()
    ? formatTimeOfDay(start)
    : `${formatTimeOfDay(start)} – ${formatTimeOfDay(end)}`;
  return `${date} · ${times}`;
}
</script>
