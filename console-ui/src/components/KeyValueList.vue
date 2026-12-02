<script setup lang="ts">
import { useSlots } from 'vue'
import { RouterLink } from 'vue-router'
import { slug } from '../lib/slug'
import type { RouteLocationRaw } from 'vue-router'
import CopyButton from './CopyButton.vue'

/**
 * The facts about one thing, as a `<dl>` grid: label above, value below.
 *
 * Every detail page wrote its own, and they drifted — one used an em dash for "not set",
 * another left the box empty (which reads as "still loading"), a third printed `null`. Here an
 * empty value is always a quiet dash, a value that is an identifier can be monospaced and
 * copied in place, and a value that names another object links to it.
 *
 * Items are data; a `#value-<key>` slot overrides how one value renders. The key is `item.key`,
 * or else the label slugified ("Created at" → `#value-created-at`; a slot named after the raw
 * label still works) (a status pill, a commit with its subject). For a fact that is not a
 * label/value pair at all, put your own `<div><dt/><dd/></div>` in the default slot — it joins
 * the same grid.
 */
export interface KeyValue {
  label: string
  value?: string | number | boolean | null
  /** Slot name and v-for key, when two labels repeat. Default: the label. */
  key?: string
  /** Identifiers, hashes, addresses: monospaced. */
  mono?: boolean
  /** A copy button: `true` copies the value, a string copies that instead. */
  copy?: boolean | string
  /** The value links to this route. */
  to?: RouteLocationRaw
  /** Full value on hover — for a shortened one. */
  title?: string
  /** Columns this fact spans: long values (a description, a commit subject). */
  span?: 1 | 2 | 3 | 'full'
}

withDefaults(
  defineProps<{
    items?: KeyValue[]
    /** Columns from the `sm` breakpoint up; one column below it. */
    columns?: 1 | 2 | 3 | 4
    /** No card around it, for a list inside a panel that already has one. */
    plain?: boolean
  }>(),
  { items: () => [], columns: 3, plain: false },
)

// Literal class names so Tailwind's scanner finds them.
const colsClass = { 1: '', 2: 'sm:grid-cols-2', 3: 'sm:grid-cols-3', 4: 'sm:grid-cols-2 lg:grid-cols-4' } as const
const spanClass = { 1: '', 2: 'sm:col-span-2', 3: 'sm:col-span-3', full: 'col-span-full' } as const

const slots = useSlots()
const keyOf = (it: KeyValue) => it.key ?? it.label
const slotOf = (it: KeyValue) =>
  it.key ?? (slots[`value-${it.label}`] ? it.label : slug(it.label))

function empty(v: KeyValue['value']): boolean {
  return v === null || v === undefined || v === ''
}

function text(v: KeyValue['value']): string {
  if (typeof v === 'boolean') return v ? 'Yes' : 'No'
  return String(v)
}
</script>

<template>
  <dl
    class="grid grid-cols-1 gap-x-6 gap-y-4 text-sm"
    :class="[colsClass[columns], !plain && 'surface rounded-[var(--radius-card)] p-5']"
  >
    <div v-for="it in items" :key="keyOf(it)" class="min-w-0" :class="it.span && spanClass[it.span]">
      <dt class="eyebrow">{{ it.label }}</dt>
      <dd class="mt-1 flex min-w-0 items-center gap-1 leading-snug" :class="it.mono && 'font-mono text-[0.8125rem]'">
        <slot :name="`value-${slotOf(it)}`" :item="it">
          <span v-if="empty(it.value)" class="subtle" aria-label="Not set">—</span>
          <RouterLink
            v-else-if="it.to"
            :to="it.to"
            class="min-w-0 truncate text-[var(--accent-text)] hover:underline"
            :title="it.title"
          >
            {{ text(it.value) }}
          </RouterLink>
          <span v-else class="min-w-0 break-words" :title="it.title">{{ text(it.value) }}</span>
          <CopyButton
            v-if="it.copy && !empty(it.value)"
            :text="typeof it.copy === 'string' ? it.copy : text(it.value)"
            size="xs"
            label=""
            :aria-label="`Copy ${it.label}`"
            class="shrink-0"
          />
        </slot>
      </dd>
    </div>
    <slot />
  </dl>
</template>
