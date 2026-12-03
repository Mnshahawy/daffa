<script setup lang="ts">
import { computed } from 'vue'

/**
 * Placeholder lines for content that has not loaded: a detail page's facts, a card's body.
 * DataTable draws its own (at the table's shape); this is for everything that is not a table.
 *
 * Draw it at the shape of what is coming — three lines for a three-line paragraph, a short
 * bar for a title — so nothing moves when the real content replaces it. "Loading…" in a
 * corner instead collapses the page to one line and then throws it back open.
 *
 * Hidden from screen readers; the region it stands in for should carry `aria-busy`.
 */
const props = withDefaults(
  defineProps<{
    /** Number of lines. */
    lines?: number
    /**
     * Width of each line: one value for all, or one per line. Default: full width with a
     * shorter last line, the way a paragraph ends.
     */
    width?: string | string[]
    /** Line height class. Default `h-3` (text-sm). */
    height?: string
  }>(),
  { lines: 1, height: 'h-3' },
)

const widths = computed(() =>
  Array.from({ length: props.lines }, (_, i) => {
    if (Array.isArray(props.width)) return props.width[i] ?? props.width[props.width.length - 1]
    if (props.width) return props.width
    return props.lines > 1 && i === props.lines - 1 ? '60%' : '100%'
  }),
)
</script>

<template>
  <div class="flex flex-col gap-2" aria-hidden="true">
    <span v-for="(w, i) in widths" :key="i" class="skeleton block" :class="height" :style="{ width: w }" />
  </div>
</template>
