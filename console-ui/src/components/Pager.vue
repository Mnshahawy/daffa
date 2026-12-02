<script setup lang="ts">
import { computed, useId } from 'vue'
import AppIcon from './AppIcon.vue'
import BaseButton from './BaseButton.vue'
import Select from './Select.vue'

/**
 * Prev / Next for a cursor-paged list, with the page size and where you are.
 *
 * No page numbers, on purpose. A cursor API cannot jump to page 7, and a numbered pager over
 * one either lies (the numbers are guesses) or walks every page in between to get there. What
 * the person can honestly be told is which rows they are looking at and, when the server
 * offers one, roughly how many there are: "51–100 of ~1,240". The tilde stays unless the
 * caller says the total is exact — an estimate presented as a count is how somebody ends up
 * telling a customer the wrong number. On the last page there is nothing left to estimate:
 * the total is where the page ends, and it is shown without the tilde.
 *
 * Pairs with `usePagedList`: its `hasPrev`, `hasNext`, `loading`, `rangeStart`, `count` and
 * `total` map straight onto these props. The page size is a `v-model` the caller feeds into
 * its query params — changing it starts again from the first page, because the cursor from
 * a 25-row page means nothing to a 100-row one.
 */
const props = withDefaults(
  defineProps<{
    hasPrev: boolean
    hasNext: boolean
    loading?: boolean
    /** 1-based index of the first row on this page. */
    rangeStart: number
    /** Rows on this page. */
    count: number
    totalEstimate?: number | null
    /** The total is a real count, not an estimate: drop the "~". */
    exact?: boolean
    pageSizes?: number[]
    /**
     * `limit`: the read takes only a limit, no cursor (the newest N of something). No Prev/Next,
     * and the summary says "First 50" when the page came back full — there may be more, and
     * raising the limit is the way to see them — or "12 rows" when it did not.
     */
    mode?: 'cursor' | 'limit'
  }>(),
  { loading: false, totalEstimate: undefined, exact: false, pageSizes: () => [25, 50, 100], mode: 'cursor' },
)

const pageSize = defineModel<number>('pageSize')

const emit = defineEmits<{ prev: []; next: [] }>()

const sizeId = useId()

const fmt = new Intl.NumberFormat()

const summary = computed(() => {
  if (props.mode === 'limit') {
    if (props.count === 0) return 'No rows'
    const full = pageSize.value !== undefined && props.count >= pageSize.value
    return full ? `First ${fmt.format(props.count)}` : `${fmt.format(props.count)} ${props.count === 1 ? 'row' : 'rows'}`
  }
  if (props.count === 0) return props.rangeStart > 1 ? 'No more rows' : 'No rows'
  const end = props.rangeStart + props.count - 1
  const range = `${fmt.format(props.rangeStart)}–${fmt.format(end)}`
  // On the last page the total is no longer an estimate: it is where this page ends.
  if (!props.hasNext) return `${range} of ${fmt.format(end)}`
  const t = props.totalEstimate
  if (t === undefined || t === null) return range
  // An estimate smaller than what is already on screen is stale; showing "51–100 of ~60" would
  // only make the person distrust the rest of the numbers.
  const total = Math.max(t, end)
  return `${range} of ${props.exact ? '' : '~'}${fmt.format(total)}`
})

// Hide the controls when there is nowhere to go and nothing to choose — a lone "1–12" is enough.
const showNav = computed(() => props.mode !== 'limit' && (props.hasPrev || props.hasNext))
</script>

<template>
  <nav class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2" aria-label="Pagination">
    <p class="muted text-xs tabular-nums" aria-live="polite">{{ summary }}</p>

    <div class="flex items-center gap-3">
      <div v-if="pageSize !== undefined" class="flex items-center gap-1.5">
        <label :for="sizeId" class="subtle text-xs">Rows</label>
        <Select
          :id="sizeId"
          v-model.number="pageSize"
          select-class="py-1 pl-2 text-xs tabular-nums"
          class="w-[4.75rem]"
        >
          <option v-for="n in pageSizes" :key="n" :value="n">{{ n }}</option>
        </Select>
      </div>

      <div v-if="showNav" class="flex items-center gap-1">
        <BaseButton
          intent="ghost"
          size="xs"
          icon
          label="Previous page"
          :disabled="!hasPrev || loading"
          @click="emit('prev')"
        >
          <AppIcon name="chevronLeft" class="size-3.5 rtl:rotate-180" />
        </BaseButton>
        <BaseButton
          intent="ghost"
          size="xs"
          icon
          label="Next page"
          :disabled="!hasNext || loading"
          @click="emit('next')"
        >
          <AppIcon name="chevronRight" class="size-3.5 rtl:rotate-180" />
        </BaseButton>
      </div>
    </div>
  </nav>
</template>
