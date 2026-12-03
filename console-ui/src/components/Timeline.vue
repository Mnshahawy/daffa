<script setup lang="ts" generic="T extends TimelineItem">
import { computed } from 'vue'
import { ago } from '../lib/format'
import { toneVar, type Tone } from '../lib/status'

/**
 * A history: what happened, and when, one event per row — a status history, an audit trail,
 * the versions of a key.
 *
 * The time sits in its own narrow column right beside its event, never at the far end of a
 * wide row: a timestamp a table pushes to the other edge of the screen is read against the
 * wrong event as often as the right one. Between time and content runs a rail with a dot per
 * event, coloured by its `tone`, so a run of failures reads as a run before a word of it does.
 *
 * Time by default is absolute (when exactly — what an incident report needs) with the
 * relative form beneath (how long ago — what scanning needs); the full timestamp is the
 * tooltip. `#time` replaces it.
 *
 * `order` sorts the items by `at` and says so in a caption above the list. A history whose
 * direction is not stated gets read backwards; one that states it had better be telling the
 * truth, so the component does the sorting rather than trusting the caption to the caller.
 * Without `order` the items are shown as given, with no caption.
 *
 * An event whose time is not known (no `at`, or one that does not parse) still gets a row: its
 * time column says so (`unknownLabel`, default "Time unknown") rather than going blank, and
 * with `order` it sorts LAST in either direction — it cannot be placed, and putting it first
 * would read as "most recent".
 *
 * Semantics: an `<ol>` (the order is the point) and a `<time datetime>` per event.
 */
export interface TimelineItem {
  /** ISO 8601 timestamp of the event. Absent or unparseable: shown as unknown, sorted last. */
  at?: string | null
  key: string | number
  /** Colour of the event's dot. Default neutral. */
  tone?: Tone
  /** Shown as the title when there is no `#title` slot. */
  title?: string
}

const props = withDefaults(
  defineProps<{
    items: T[]
    /** Sort by `at` and caption the direction. Omit to show the items as given. */
    order?: 'newest-first' | 'oldest-first'
    /** Tighter rows, for a timeline inside a panel. */
    dense?: boolean
    /** The time column of an event with no known time. */
    unknownLabel?: string
  }>(),
  { order: undefined, dense: false, unknownLabel: 'Time unknown' },
)

defineSlots<{
  time?: (p: { item: T }) => unknown
  title?: (p: { item: T }) => unknown
  meta?: (p: { item: T }) => unknown
  body?: (p: { item: T }) => unknown
  empty?: () => unknown
}>()

/** Epoch ms, or undefined for an event whose time is not known. */
const ms = (iso?: string | null): number | undefined => {
  if (!iso) return undefined
  const t = new Date(iso).getTime()
  return Number.isNaN(t) ? undefined : t
}
const known = (item: TimelineItem) => ms(item.at) !== undefined

const shown = computed(() => {
  if (!props.order) return props.items
  const sign = props.order === 'newest-first' ? -1 : 1
  // Array.prototype.sort is stable, so events with one timestamp — and the unknown ones,
  // among themselves — keep the caller's order.
  return [...props.items].sort((a, b) => {
    const x = ms(a.at)
    const y = ms(b.at)
    if (x === undefined || y === undefined) return (x === undefined ? 1 : 0) - (y === undefined ? 1 : 0)
    return sign * (x - y)
  })
})

const thisYear = new Date().getFullYear()
function stamp(iso: string): string {
  const d = new Date(iso)
  return d.toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    ...(d.getFullYear() !== thisYear ? { year: 'numeric' } : {}),
    hour: '2-digit',
    minute: '2-digit',
  })
}
const full = (iso: string) => new Date(iso).toLocaleString()

const dot = (t?: Tone) => toneVar[t ?? 'neutral']
</script>

<template>
  <div>
    <p v-if="order && shown.length" class="subtle mb-2 text-xs">
      {{ order === 'newest-first' ? 'Newest first' : 'Oldest first' }}
    </p>

    <slot v-if="!shown.length" name="empty" />

    <ol v-else class="grid" :class="dense ? 'grid-cols-[6.5rem_1rem_1fr]' : 'grid-cols-[8rem_1.25rem_1fr]'">
      <li
        v-for="(item, i) in shown"
        :key="item.key"
        class="col-span-3 grid grid-cols-subgrid"
      >
        <div class="text-end text-xs tabular-nums" :class="dense ? 'pe-2 pt-0.5' : 'pe-3 pt-0.5'">
          <slot name="time" :item="item">
            <time v-if="known(item)" :datetime="item.at!" :title="full(item.at!)" class="flex flex-col items-end">
              <span class="muted whitespace-nowrap">{{ stamp(item.at!) }}</span>
              <span v-if="!dense" class="subtle whitespace-nowrap">{{ ago(item.at!, { terse: true }) }}</span>
            </time>
            <span v-else class="subtle italic">{{ unknownLabel }}</span>
          </slot>
        </div>

        <!-- The rail: a line from each dot down to the next one (past the row's own bottom, to
             the next dot's offset), none after the last; the event's dot on it. -->
        <div class="relative flex justify-center" aria-hidden="true">
          <span
            v-if="i < shown.length - 1"
            class="absolute -bottom-1.5 w-px"
            :class="dense ? 'top-2' : 'top-2.5'"
            :style="{ background: 'var(--border)' }"
          />
          <span
            class="relative mt-1.5 size-2 rounded-full ring-2"
            :style="{ background: dot(item.tone), '--tw-ring-color': 'var(--surface)' }"
          />
        </div>

        <div class="min-w-0 ps-1" :class="i < shown.length - 1 && (dense ? 'pb-2.5' : 'pb-5')">
          <div class="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm">
            <span class="font-medium">
              <slot name="title" :item="item">{{ item.title }}</slot>
            </span>
            <span v-if="$slots.meta" class="subtle text-xs">
              <slot name="meta" :item="item" />
            </span>
          </div>
          <div v-if="$slots.body" class="muted mt-1 text-sm">
            <slot name="body" :item="item" />
          </div>
        </div>
      </li>
    </ol>
  </div>
</template>
