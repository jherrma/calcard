// @vitest-environment nuxt
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount } from '@vue/test-utils';
import { defineComponent, h, ref, nextTick } from 'vue';
import { useCalendarAutoSize, CALENDAR_RESIZE_DELAY, CALENDAR_RESIZE_MAX_WAIT } from './useCalendarAutoSize';

// A ResizeObserver whose callback the test calls by hand.
const observers: FakeResizeObserver[] = [];
class FakeResizeObserver {
  observed: Element[] = [];
  disconnected = false;
  constructor(public callback: ResizeObserverCallback) {
    observers.push(this);
  }
  observe(el: Element) { this.observed.push(el); }
  unobserve() {}
  disconnect() { this.disconnected = true; }
  fire() { this.callback([], this as unknown as ResizeObserver); }
}

// The observer on the test component's element (the Nuxt test app may hold
// observers of its own).
function observerOf(el: Element) {
  const found = observers.filter(o => o.observed.includes(el));
  expect(found).toHaveLength(1);
  return found[0]!;
}

function mountWith(updateSize: () => void) {
  return mount(defineComponent({
    setup() {
      const el = ref<HTMLElement>();
      useCalendarAutoSize(el, updateSize);
      return () => h('div', { ref: el });
    },
  }));
}

describe('useCalendarAutoSize', () => {
  beforeEach(() => {
    observers.length = 0;
    vi.useFakeTimers();
    vi.stubGlobal('ResizeObserver', FakeResizeObserver);
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('observes the calendar element', async () => {
    const wrapper = mountWith(() => {});
    await nextTick();

    expect(observerOf(wrapper.element).observed).toEqual([wrapper.element]);
    wrapper.unmount();
  });

  it('re-measures once the size has settled', async () => {
    const updateSize = vi.fn();
    const wrapper = mountWith(updateSize);
    await nextTick();
    const observer = observerOf(wrapper.element);

    // The layout's 300 ms padding transition: one size change per frame.
    observer.fire();
    vi.advanceTimersByTime(16);
    observer.fire();
    vi.advanceTimersByTime(16);
    observer.fire();
    expect(updateSize).not.toHaveBeenCalled();

    vi.advanceTimersByTime(CALENDAR_RESIZE_DELAY);
    expect(updateSize).toHaveBeenCalledTimes(1);
    wrapper.unmount();
  });

  it('keeps re-measuring while the size keeps changing', async () => {
    const updateSize = vi.fn();
    const wrapper = mountWith(updateSize);
    await nextTick();
    const observer = observerOf(wrapper.element);

    for (let t = 0; t <= CALENDAR_RESIZE_MAX_WAIT; t += 20) {
      observer.fire();
      vi.advanceTimersByTime(20);
    }
    expect(updateSize).toHaveBeenCalled();
    wrapper.unmount();
  });

  it('stops observing when the page goes away', async () => {
    const wrapper = mountWith(() => {});
    await nextTick();

    const observer = observerOf(wrapper.element);

    wrapper.unmount();

    expect(observer.disconnected).toBe(true);
  });
});
