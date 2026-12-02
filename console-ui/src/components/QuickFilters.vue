<script setup lang="ts" generic="V extends string | number">
import { toneVar, type Tone } from '../lib/status'

/**
 * Mutually exclusive quick filters: All · Failed · Running · …, one of them on.
 *
 * A select hides the choices behind a click; these keep them on screen, which is right when
 * there are a handful and the person will flip between them. Each button says whether it is
 * on with `aria-pressed`, not only with colour, and the group is named so a screen reader
 * hears "Filter by outcome, Failed, pressed" rather than a row of unlabelled buttons.
 *
 * `count` is the number of rows that filter would show, when the server can say. A filter
 * with a count of 0 stays clickable — it is a real answer ("nothing failed"), not an error.
 * `tone` colours the count when it means something (failures in danger), never the label.
 */
export interface QuickFilter<V> {
  value: V
  label: string
  count?: number
  tone?: Tone
}

defineProps<{
  options: QuickFilter<V>[]
  /** Accessible name for the group, e.g. "Filter by outcome". */
  label: string
}>()

const model = defineModel<V>({ required: true })

const fmt = new Intl.NumberFormat()
</script>

<template>
  <div
    class="inline-flex flex-wrap items-center gap-0.5 rounded-[var(--radius-control)] p-0.5"
    :style="{ background: 'var(--surface-sunken)' }"
    role="group"
    :aria-label="label"
  >
    <button
      v-for="o in options"
      :key="o.value"
      type="button"
      class="inline-flex items-center gap-1.5 rounded-[calc(var(--radius-control)-2px)] px-2.5 py-1 text-xs transition"
      :class="model === o.value ? 'font-medium shadow-sm' : 'muted hover:text-[var(--text)]'"
      :style="model === o.value ? { background: 'var(--surface-raised)', color: 'var(--text)' } : undefined"
      :aria-pressed="model === o.value"
      @click="model = o.value"
    >
      {{ o.label }}
      <span
        v-if="o.count !== undefined"
        class="text-[11px] font-medium tabular-nums"
        :style="{ color: o.tone && o.count > 0 ? toneVar[o.tone] : 'var(--text-subtle)' }"
      >
        {{ fmt.format(o.count) }}
      </span>
    </button>
  </div>
</template>
