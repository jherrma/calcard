// @vitest-environment nuxt
import { describe, it, expect } from 'vitest';
import { mount } from '@vue/test-utils';
import UpcomingEventsCard from './UpcomingEventsCard.vue';
import type { UpcomingEvent } from '~/types/calendar';

// SCOPE: what the card shows when GET /events/upcoming failed (#269). The
// store keeps the last good list on a failed refresh, so the warning must show
// on its own and above a kept list, and never next to the "No upcoming events"
// empty state, which would claim the calendar is empty.

const NOW = new Date(2026, 6, 30, 10, 0).getTime();

function occurrence(id: string, summary: string): UpcomingEvent {
  return {
    id,
    calendar_id: 1,
    uid: `uid-${id}`,
    summary,
    start: new Date(2026, 6, 30, 14, 0).toISOString(),
    end: new Date(2026, 6, 30, 15, 0).toISOString(),
    all_day: false,
    is_recurring: false,
    calendar_uuid: 'cal-1',
    calendar_name: 'Work',
    calendar_color: '#123456',
  };
}

function mountCard(props: { events: UpcomingEvent[]; failed?: boolean; loading?: boolean }) {
  return mount(UpcomingEventsCard, { props: { now: NOW, ...props } });
}

describe('UpcomingEventsCard', () => {
  it('shows the failure instead of the empty state when nothing was ever loaded', () => {
    const wrapper = mountCard({ events: [], failed: true });

    const alert = wrapper.get('[role="alert"]');
    expect(alert.text()).toBe('Could not load upcoming events. Try refreshing.');
    expect(wrapper.text()).not.toContain('No upcoming events');
    expect(wrapper.find('ul').exists()).toBe(false);
  });

  it('keeps the last list under the warning when a refresh failed', () => {
    const wrapper = mountCard({ events: [occurrence('a', 'Standup')], failed: true });

    expect(wrapper.find('[role="alert"]').exists()).toBe(true);
    const rows = wrapper.findAll('li');
    expect(rows).toHaveLength(1);
    expect(rows[0]!.text()).toContain('Standup');
    expect(rows[0]!.text()).toContain('Work');
  });

  it('shows no warning when the load succeeded', () => {
    const empty = mountCard({ events: [] });
    expect(empty.find('[role="alert"]').exists()).toBe(false);
    expect(empty.text()).toContain('No upcoming events');

    const listed = mountCard({ events: [occurrence('a', 'Standup')] });
    expect(listed.find('[role="alert"]').exists()).toBe(false);
    expect(listed.findAll('li')).toHaveLength(1);
  });
});
