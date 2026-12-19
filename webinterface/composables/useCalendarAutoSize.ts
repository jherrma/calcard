import type { Ref } from 'vue';

/** How long the size must hold still before the calendar re-measures, in ms. */
export const CALENDAR_RESIZE_DELAY = 50;
/** The longest the calendar waits while its size keeps changing, in ms. */
export const CALENDAR_RESIZE_MAX_WAIT = 200;

/**
 * Re-measures a FullCalendar whenever its own element changes size.
 *
 * FullCalendar (6.1) measures itself on a window `resize` only, 100 ms after
 * the last one. On the calendar page that is too early: crossing the `lg`
 * breakpoint docks the app sidebar, and the layout's content column animates
 * its left padding over 300 ms (`transition-all duration-300`), so the
 * calendar measured a column that was still moving and kept that width until
 * the next window resize. A ResizeObserver on the calendar's element sees
 * every change of its width, whatever caused it (the transition, the sidebar,
 * the toolbar wrapping), and `updateSize()` runs once the size has settled.
 *
 * The observer is removed with the calling component's scope.
 */
export function useCalendarAutoSize(target: Readonly<Ref<HTMLElement | undefined>>, updateSize: () => void) {
  const debounced = useDebounceFn(updateSize, CALENDAR_RESIZE_DELAY, { maxWait: CALENDAR_RESIZE_MAX_WAIT });
  return useResizeObserver(target, () => {
    debounced();
  });
}
