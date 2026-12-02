<script setup lang="ts">
import AppIcon from './AppIcon.vue'
import BaseButton from './BaseButton.vue'

/**
 * The one row above a list: search, quick filters, selects, and the list's own actions.
 *
 * Every list grew its controls wherever there was room — a search box here, a select in the
 * page header there, a status toggle under the table — so the same filter lived in a
 * different place on every page. One row, one order: search first (what most people reach
 * for), then the narrowing controls, then actions pushed to the far end where the eye
 * expects a verb.
 *
 * "Clear filters" appears only when a filter is actually on (`active`), and is the way out of
 * an empty result the person filtered themselves into. With `useQueryState`, `active` is
 * `!qs.$isDefault('q', 'state')` and `@clear` is `qs.$reset('q', 'state')`.
 */
defineProps<{
  /** Some filter differs from its default; shows "Clear filters". */
  active?: boolean
  /** Accessible name for the filter group. */
  label?: string
  /** Width of the #search cell. Default `w-full sm:w-64`. */
  searchClass?: string
}>()

const emit = defineEmits<{ clear: [] }>()
</script>

<template>
  <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2" role="search" :aria-label="label ?? 'Filters'">
    <div v-if="$slots.search" :class="searchClass ?? 'w-full sm:w-64'">
      <slot name="search" />
    </div>

    <slot />

    <BaseButton v-if="active" intent="ghost" size="xs" @click="emit('clear')">
      <AppIcon name="x" class="size-3" />
      Clear filters
    </BaseButton>

    <div v-if="$slots.actions" class="ml-auto flex flex-wrap items-center gap-2">
      <slot name="actions" />
    </div>
  </div>
</template>
