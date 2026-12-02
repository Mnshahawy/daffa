<script setup lang="ts" generic="V extends string | number">
import { computed } from 'vue'
import { toneVar, type Tone } from '../lib/status'

/**
 * Quick filters: All · Failed · Running · …, kept on screen instead of behind a select.
 *
 * A select hides the choices behind a click; these keep them on screen, which is right when
 * there are a handful and the person will flip between them. Each button says whether it is
 * on with `aria-pressed`, not only with colour, and the group is named so a screen reader
 * hears "Filter by outcome, Failed, pressed" rather than a row of unlabelled buttons.
 *
 * One at a time by default (`v-model` is a value). With `multiple` the model is an array and
 * each button toggles — for a server filter that takes several values (statuses[]) — and
 * `allLabel` adds a leading "All" that is pressed when nothing is, and clears the rest.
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

const props = defineProps<{
  options: QuickFilter<V>[]
  /** Accessible name for the group, e.g. "Filter by outcome". */
  label: string
  multiple?: boolean
  /** With `multiple`: a leading button for "no filter", pressed when the model is empty. */
  allLabel?: string
}>()

const model = defineModel<V | V[]>({ required: true })

const picked = computed<V[]>(() =>
  Array.isArray(model.value) ? model.value : model.value === undefined ? [] : [model.value],
)
const on = (v: V) => (props.multiple ? picked.value.includes(v) : model.value === v)

function press(v: V) {
  if (!props.multiple) {
    model.value = v
    return
  }
  model.value = on(v) ? picked.value.filter((x) => x !== v) : [...picked.value, v]
}

const fmt = new Intl.NumberFormat()
const base =
  'inline-flex items-center gap-1.5 rounded-[calc(var(--radius-control)-2px)] px-2.5 py-1 text-xs transition'
const onStyle = { background: 'var(--surface-raised)', color: 'var(--text)' }
</script>

<template>
  <div
    class="inline-flex flex-wrap items-center gap-0.5 rounded-[var(--radius-control)] p-0.5"
    :style="{ background: 'var(--surface-sunken)' }"
    role="group"
    :aria-label="label"
  >
    <button
      v-if="multiple && allLabel"
      type="button"
      :class="[base, picked.length === 0 ? 'font-medium shadow-sm' : 'muted hover:text-[var(--text)]']"
      :style="picked.length === 0 ? onStyle : undefined"
      :aria-pressed="picked.length === 0"
      @click="model = []"
    >
      {{ allLabel }}
    </button>
    <button
      v-for="o in options"
      :key="o.value"
      type="button"
      :class="[base, on(o.value) ? 'font-medium shadow-sm' : 'muted hover:text-[var(--text)]']"
      :style="on(o.value) ? onStyle : undefined"
      :aria-pressed="on(o.value)"
      @click="press(o.value)"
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
