// @vitest-environment nuxt
import { afterEach, describe, expect, it } from 'vitest';
import { enableAutoUnmount, mount } from '@vue/test-utils';
import { createTestingPinia } from '@pinia/testing';
import ShareDialog from './ShareDialog.vue';
import SharePanel from './SharePanel.vue';
import PublicLinkPanel from './PublicLinkPanel.vue';

// SCOPE (#254): `public-link-only`, used for the generated Birthdays calendar,
// leaves out everything about sharing with people and keeps the public link.

enableAutoUnmount(afterEach);

function mountDialog(props: Record<string, unknown> = {}) {
  return mount(ShareDialog, {
    props: { visible: true, resourceType: 'calendar', resourceUuid: 'cal-1', resourceName: 'Birthdays', ...props },
    shallow: true,
    global: {
      plugins: [createTestingPinia()],
      stubs: { Dialog: { template: '<div><slot /><slot name="footer" /></div>' } },
    },
  });
}

describe('ShareDialog', () => {
  it('offers people and the public link for a calendar', () => {
    const wrapper = mountDialog();
    expect(wrapper.findComponent(SharePanel).exists()).toBe(true);
    expect(wrapper.getComponent(PublicLinkPanel).props('calendarUuid')).toBe('cal-1');
    expect(wrapper.text()).toContain('Status');
  });

  it('offers only the public link with public-link-only', () => {
    const wrapper = mountDialog({ publicLinkOnly: true });
    expect(wrapper.findComponent(SharePanel).exists()).toBe(false);
    expect(wrapper.getComponent(PublicLinkPanel).props('calendarUuid')).toBe('cal-1');
    expect(wrapper.text()).not.toContain('Status');
  });
});
