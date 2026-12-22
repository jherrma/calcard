<template>
  <!-- The reader-side "show in birthday calendar" switch of every address
       book shared with the user (#254). Applied at once: the server rebuilds
       the Birthdays calendar. The user's own books are always included. -->
  <div
    v-if="sharedBooks.length > 0"
    class="bg-surface-0 dark:bg-surface-900 rounded-xl border border-surface-200 dark:border-surface-800 p-6"
  >
    <h3 class="text-base font-semibold text-surface-900 dark:text-surface-0">Birthdays calendar</h3>
    <p class="text-sm text-surface-500 dark:text-surface-400 mt-1 mb-4">
      Choose which address books shared with you add their birthdays to your Birthdays calendar.
      Your own address books are always included.
    </p>
    <ul class="space-y-3">
      <li v-for="book in sharedBooks" :key="book.UUID" class="flex items-center gap-3">
        <!-- The switch keeps its own state once clicked; the key rebuilds it
             from the stored setting after a refused change. -->
        <InputSwitch
          :key="refusals[book.UUID] ?? 0"
          :model-value="book.show_in_birthday_calendar !== false"
          :input-id="`bday-book-${book.UUID}`"
          :disabled="toggling === book.UUID"
          @update:model-value="toggle(book, $event)"
        />
        <label :for="`bday-book-${book.UUID}`" class="text-sm text-surface-700 dark:text-surface-300 cursor-pointer">
          {{ book.Name }}
          <span v-if="book.owner?.display_name" class="text-surface-500 dark:text-surface-400">
            · shared by {{ book.owner.display_name }}
          </span>
        </label>
      </li>
    </ul>
  </div>
</template>

<script setup lang="ts">
import type { AddressBook } from '~/types/contacts';

const contactsStore = useContactsStore();
const toast = useAppToast();

const sharedBooks = computed(() => contactsStore.addressBooks.filter((ab: AddressBook) => ab.shared));
const toggling = ref<string | null>(null);
/** Refused changes per book, by UUID. */
const refusals = ref<Record<string, number>>({});

async function toggle(book: AddressBook, show: boolean) {
  toggling.value = book.UUID;
  try {
    await contactsStore.setBirthdayCalendarVisibility(book.UUID, show);
    toast.success(show ? `Birthdays from "${book.Name}" are shown` : `Birthdays from "${book.Name}" are hidden`);
  } catch (e: any) {
    refusals.value[book.UUID] = (refusals.value[book.UUID] ?? 0) + 1;
    toast.error(e?.data?.error || 'Failed to change the birthday calendar');
  } finally {
    toggling.value = null;
  }
}

onMounted(() => {
  void contactsStore.fetchAddressBooks();
});

defineExpose({ toggle, sharedBooks });
</script>
