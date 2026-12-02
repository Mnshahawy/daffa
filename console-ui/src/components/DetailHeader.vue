<script setup lang="ts">
import { RouterLink } from 'vue-router'
import type { RouteLocationRaw } from 'vue-router'
import PageHeader from './PageHeader.vue'
import StatusPill from './StatusPill.vue'
import type { Status } from '../lib/status'

/**
 * The top of an object's page: where it sits (crumbs), what it is called, what state it is
 * in, the three or four facts you would otherwise scroll for, and what you can do to it.
 *
 * The state goes beside the name, not in a card further down, because "is it healthy?" is
 * the first question anybody opens an object page to answer. The facts row is for what
 * identifies the object at a glance (owner, created, size) — the full list belongs in a
 * KeyValueList below, and repeating all of it up here only pushes the content off screen.
 */
export interface Fact {
  label: string
  value?: string | number | null
  mono?: boolean
  to?: RouteLocationRaw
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
      class="mt-2 flex flex-wrap items-baseline gap-x-5 gap-y-1 text-xs tabular-nums"
    >
      <div v-for="f in facts" :key="f.label" class="flex min-w-0 items-baseline gap-1.5">
        <dt class="subtle">{{ f.label }}</dt>
        <dd class="min-w-0 truncate" :class="f.mono && 'font-mono'" :title="f.title">
          <span v-if="f.value === null || f.value === undefined || f.value === ''" class="subtle">—</span>
          <RouterLink v-else-if="f.to" :to="f.to" class="text-[var(--accent-text)] hover:underline">
            {{ f.value }}
          </RouterLink>
          <template v-else>{{ f.value }}</template>
        </dd>
      </div>
      <slot name="facts" />
    </dl>
  </PageHeader>
</template>
