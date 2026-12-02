<script setup lang="ts">
import { useSlots } from 'vue'
import { RouterLink } from 'vue-router'
import type { RouteLocationRaw } from 'vue-router'
import CopyButton from './CopyButton.vue'
import PageHeader from './PageHeader.vue'
import StatusPill from './StatusPill.vue'
import type { Status } from '../lib/status'
import { slug } from '../lib/slug'

/**
 * The top of an object's page: where it sits (crumbs), what it is called, what state it is
 * in, the three or four facts you would otherwise scroll for, and what you can do to it.
 *
 * The state goes beside the name, not in a card further down, because "is it healthy?" is
 * the first question anybody opens an object page to answer. The facts row is for what
 * identifies the object at a glance (owner, created, size) — the full list belongs in a
 * KeyValueList below, and repeating all of it up here only pushes the content off screen.
 *
 * A fact can be copied (an id), can link (its owner, shown by name while linking by id), and
 * can be replaced wholesale by a `#fact-<key>` slot — key is `fact.key` or the slugified
 * label — which renders in the fact's own place, so custom and plain facts interleave in
 * the order of `facts`. `#facts` appends after them.
 */
export interface Fact {
  label: string
  value?: string | number | null
  /** What is shown, when it differs from `value` (which is what gets copied). */
  display?: string
  /** Slot name and v-for key. Default: the label, slugified. */
  key?: string
  mono?: boolean
  to?: RouteLocationRaw
  /** A copy button: `true` copies `value`, a string copies that instead. */
  copy?: boolean | string
  /** Full value on hover — for a shortened one (an id, a relative time). */
  title?: string
}

defineProps<{
  title: string
  crumbs?: { label: string; to: RouteLocationRaw }[]
  description?: string
  count?: string | number
  statuses?: Status[]
  facts?: Fact[]
}>()

const slots = useSlots()
const keyOf = (f: Fact) => f.key ?? slug(f.label)
const blank = (f: Fact) => f.value === null || f.value === undefined || f.value === ''
</script>

<template>
  <PageHeader :title="title" :crumbs="crumbs" :description="description" :count="count">
    <template v-if="statuses?.length || $slots.status" #meta>
      <div class="flex flex-wrap items-center gap-1.5">
        <StatusPill v-for="(s, i) in statuses" :key="i" :status="s" />
        <slot name="status" />
      </div>
    </template>

    <template v-if="$slots.actions" #actions>
      <slot name="actions" />
    </template>

    <dl
      v-if="facts?.length || $slots.facts"
      class="mt-2 flex flex-wrap items-center gap-x-5 gap-y-1 text-xs tabular-nums"
    >
      <div v-for="f in facts" :key="keyOf(f)" class="flex min-w-0 items-center gap-1.5">
        <dt class="subtle">{{ f.label }}</dt>
        <dd class="flex min-w-0 items-center gap-0.5" :class="f.mono && 'font-mono'" :title="f.title">
          <slot v-if="slots[`fact-${keyOf(f)}`]" :name="`fact-${keyOf(f)}`" :fact="f" />
          <span v-else-if="blank(f) && !f.display" class="subtle">—</span>
          <RouterLink v-else-if="f.to" :to="f.to" class="truncate text-[var(--accent-text)] hover:underline">
            {{ f.display ?? f.value }}
          </RouterLink>
          <span v-else class="truncate">{{ f.display ?? f.value }}</span>
          <CopyButton
            v-if="f.copy && !blank(f)"
            :text="typeof f.copy === 'string' ? f.copy : String(f.value)"
            size="xs"
            label=""
            :aria-label="`Copy ${f.label}`"
            class="-my-1 shrink-0"
          />
        </dd>
      </div>
      <slot name="facts" />
    </dl>
  </PageHeader>
</template>
