<script setup lang="ts">
import { computed, reactive, useId, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { toneSoftVar, toneVar, type Tone } from '../lib/status'

/**
 * A tab strip and its panels.
 *
 * Panels are slots named after the tab key (`<template #logs>`), and they are LAZY: a panel is
 * not created until its tab is first opened, so a detail page with six tabs does not fire six
 * tabs' worth of requests to show one. Once opened, a panel stays mounted (hidden) so coming
 * back to it keeps its scroll position, its filters and its half-typed search — `unmount` turns
 * that off for panels that hold something live (a stream) that must stop when you leave.
 *
 * `syncQuery: 'tab'` keeps the open tab in the URL (`?tab=logs`), so a reload or a pasted link
 * lands on the same tab. The first tab is the default and leaves no key. A key in the URL that
 * names no tab — a stale link, a tab this person cannot see — falls back to the first tab
 * rather than showing a strip with nothing selected and nothing underneath.
 *
 * When the page itself must know the tab before it renders (it loads per tab), keep the tab in
 * the page instead — `useQueryState({ tab: query.oneOf([...], 'overview') })` — and bind
 * `v-model` to that ref without `syncQuery`: the page's own setup then reads the URL first,
 * where this component's would only correct it after mount.
 *
 * Keyboard: the strip is one tab stop; arrows (flipped in a right-to-left page), Home and End
 * move between tabs, per the WAI-ARIA tabs pattern with automatic activation.
 */
export interface Tab {
  key: string
  label: string
  /** A count beside the label: what is in there before you open it. */
  count?: number
  /** Colours the count when it means something (failures in danger). Default neutral. */
  badgeTone?: Tone
  disabled?: boolean
  /** Not shown at all — a tab this person may not open (gate it on a capability here). */
  hidden?: boolean
}

const props = defineProps<{
  tabs: Tab[]
  /** Keep the open tab in this query key. */
  syncQuery?: string
  /** Accessible name for the strip. */
  label?: string
  /** Unmount a panel when its tab is left, instead of keeping it hidden. */
  unmount?: boolean
}>()

const model = defineModel<string>()

const uid = useId()
const route = props.syncQuery ? useRoute() : undefined
const router = props.syncQuery ? useRouter() : undefined

const shown = computed(() => props.tabs.filter((t) => !t.hidden))
const enabled = computed(() => shown.value.filter((t) => !t.disabled))
const valid = (k: unknown): k is string => typeof k === 'string' && enabled.value.some((t) => t.key === k)
const first = computed(() => enabled.value[0]?.key ?? '')

const current = computed<string>(() => {
  if (props.syncQuery && route) {
    const q = route.query[props.syncQuery]
    const k = Array.isArray(q) ? q[0] : q
    if (valid(k)) return k
    if (k != null && k !== '') return first.value
  }
  return valid(model.value) ? model.value : first.value
})

function select(key: string) {
  if (!valid(key) || key === current.value) return
  model.value = key
  if (props.syncQuery && route && router) {
    const query = { ...route.query }
    if (key === first.value) delete query[props.syncQuery]
    else query[props.syncQuery] = key
    void router.replace({ query })
  }
}

// Keep v-model honest when the URL (or a vanished tab) decided the tab.
watch(current, (k) => {
  if (k && model.value !== k) model.value = k
}, { immediate: true })

const visited = reactive(new Set<string>())
watch(current, (k) => k && visited.add(k), { immediate: true })

const tabId = (k: string) => `${uid}-tab-${k}`
const panelId = (k: string) => `${uid}-panel-${k}`

function onKey(e: KeyboardEvent) {
  const list = enabled.value
  const i = list.findIndex((t) => t.key === current.value)
  if (i < 0) return
  const rtl = getComputedStyle(e.currentTarget as Element).direction === 'rtl'
  let next = -1
  if (e.key === 'ArrowRight') next = rtl ? i - 1 : i + 1
  else if (e.key === 'ArrowLeft') next = rtl ? i + 1 : i - 1
  else if (e.key === 'Home') next = 0
  else if (e.key === 'End') next = list.length - 1
  else return
  e.preventDefault()
  const t = list[(next + list.length) % list.length]
  select(t.key)
  document.getElementById(tabId(t.key))?.focus()
}

const fmt = new Intl.NumberFormat()
</script>

<template>
  <div>
    <div class="mb-4 flex flex-wrap gap-1" role="tablist" :aria-label="label" @keydown="onKey">
      <button
        v-for="t in shown"
        :id="tabId(t.key)"
        :key="t.key"
        type="button"
        role="tab"
        :aria-selected="current === t.key"
        :aria-controls="panelId(t.key)"
        :tabindex="current === t.key ? 0 : -1"
        :disabled="t.disabled"
        class="inline-flex items-center gap-1.5 rounded-[var(--radius-control)] px-3 py-1.5 text-sm transition disabled:opacity-45"
        :class="current === t.key ? 'font-medium' : 'muted hover:text-[var(--text)]'"
        :style="current === t.key ? { background: 'var(--accent-soft)', color: 'var(--accent-text)' } : undefined"
        @click="select(t.key)"
      >
        {{ t.label }}
        <span
          v-if="t.count !== undefined"
          class="rounded px-1 text-[11px] font-medium tabular-nums"
          :style="{
            color: t.badgeTone ? toneVar[t.badgeTone] : 'var(--text-subtle)',
            background: t.badgeTone ? toneSoftVar[t.badgeTone] : 'var(--surface-sunken)',
          }"
        >
          {{ fmt.format(t.count) }}
        </span>
      </button>
    </div>

    <template v-for="t in shown" :key="t.key">
      <div
        v-if="current === t.key || (!unmount && visited.has(t.key))"
        v-show="current === t.key"
        :id="panelId(t.key)"
        role="tabpanel"
        :aria-labelledby="tabId(t.key)"
        tabindex="0"
        class="focus-visible:outline-none"
      >
        <slot :name="t.key" :tab="t" />
      </div>
    </template>
  </div>
</template>
