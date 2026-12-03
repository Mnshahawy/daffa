<script setup lang="ts">
import { Comment, Fragment, computed, nextTick, onBeforeUnmount, onMounted, ref, useId, useSlots, watch } from 'vue'
import type { VNode } from 'vue'
import AppIcon from './AppIcon.vue'

/**
 * A select whose dropdown is OURS, not the browser's.
 *
 * A native `<select>` can be restyled shut but not open: the popup it drops is drawn by the OS,
 * ignores every theme token, and against a dark console reads as a different application — the
 * same reason the ComboBox next to it is hand-rolled. So this is a themed listbox, positioned and
 * animated like the ComboBox's, so a select and a combobox in the same row are visibly the same
 * control.
 *
 * Two ways to give it choices, and both stay supported:
 *
 * - `<option>` (and `<optgroup>`) children, exactly as with a native select — so call sites
 *   written for the native control never had to change. The options are read out of the slot's
 *   vnodes rather than rendered as DOM.
 * - an `options` prop, for what an `<option>` cannot carry: a description line, a group, the
 *   REASON an option is disabled (a greyed-out choice with no reason is a dead end), extra
 *   search keywords, and a text direction for a label that must read left-to-right (an
 *   address, a code) inside a right-to-left page.
 *
 * Sizing. The list is at least as wide as the trigger and otherwise as wide as its widest
 * option, capped at the viewport. It used to be exactly trigger-width, which clipped every
 * long option to "Addre…" in exactly the narrow filter selects where the person most needs to
 * tell options apart. `fit` goes the other way for the trigger: it sizes itself to its widest
 * option, so callers stop guessing a width class that is wrong as soon as an option is renamed.
 *
 * Search. A list long enough to scroll is found faster by typing, so past SEARCH_FROM options a
 * filter input heads the list (force it with `searchable`). It matches label, description and
 * keywords, ignoring case and accents; arrows and Enter work while typing.
 *
 * `load` makes it a lookup: options come from the caller as the person types (debounced,
 * stale answers dropped), for sets too large to send up front. The chosen option's label is
 * remembered, so the trigger keeps saying what was picked after the list moves on; `valueLabel`
 * labels a value set before any lookup ran.
 *
 * `multiple` takes an array model, keeps the list open while picking, and shows the picks as
 * chips in the trigger; Backspace on the trigger drops the last one.
 *
 * Rich rows. `#option="{ option, active, selected }"` replaces an option's label block (a name,
 * a status pill and a mono id on one row); the selection check and the multiple checkbox stay
 * the component's, so every list marks the current choice the same way. `#value="{ option,
 * label }"` does the same for the closed trigger, so a pill or an id can sit INSIDE the control
 * instead of beside it — and mono goes on the id alone, not forced over the whole trigger
 * through `selectClass`. Single mode only. It renders only when the value RESOLVES: to an
 * option (listed now, or seen before — then `option` is set) or to `valueLabel` (then `option`
 * is undefined and `label` is the valueLabel). An empty model, or a value nothing resolves,
 * shows the plain trigger: the placeholder, or nothing.
 *
 * `clearable` puts a clear button on the trigger that sets the model to `null` (`[]` with
 * `multiple`); Delete or Backspace on the trigger does the same. It replaces the "All" / "None"
 * pseudo-option: a filter that is off is an empty control, not a choice that means "no choice".
 *
 * `freeEntry` accepts a value that is not in the list: once the typed text passes `validate`
 * (default: not blank) and matches no option, a last row offers "Use “<text>”". For an id
 * pasted from elsewhere that a lookup does not return. The typed text becomes the value as is.
 *
 * `#empty="{ query }"` replaces the "No matches" line, e.g. to say what the lookup searches.
 *
 * What a real `<select>` gave for free and this cannot: the mobile system picker, and native
 * `required` validation. `required` is kept for intent (aria-required), but an empty submit is
 * caught server-side — the trade for a themed list. The listbox ARIA is built by hand below.
 */
type Value = string | number

export interface SelectOption {
  value: Value
  label: string
  /** A second, quieter line: what picking it means. */
  description?: string
  /** Heading the option is listed under. Options of one group should be contiguous. */
  group?: string
  disabled?: boolean
  /** Why it cannot be picked right now. Shown under the label; implies `disabled`. */
  disabledReason?: string
  /** Extra text the search matches, never shown (an id, a code, a former name). */
  keywords?: string
  /** Trailing quiet text, e.g. a count. */
  hint?: string
  /** Base direction of the label: 'ltr' keeps an address or a code readable in an RTL page. */
  dir?: 'ltr' | 'rtl' | 'auto'
}

const SEARCH_FROM = 8
const DEBOUNCE_MS = 250

const props = withDefaults(
  defineProps<{
    modelValue: Value | Value[] | null | undefined
    /** Populated by `v-model.number` — coerce the chosen option's value back to a number. */
    modelModifiers?: { number?: boolean }
    options?: SelectOption[]
    id?: string
    /** Accessible name, when there is no `<label for>`. */
    ariaLabel?: string
    required?: boolean
    disabled?: boolean
    /** Shown greyed when nothing is selected yet — "Choose a cluster…". */
    placeholder?: string
    /** Classes for the trigger button itself: density/type, e.g. `py-1 text-xs`. */
    selectClass?: string
    /** Size the trigger to its widest option instead of to its container. */
    fit?: boolean
    /** Filter input in the list. Default: on from SEARCH_FROM options, and always with `load`. */
    searchable?: boolean
    searchPlaceholder?: string
    emptyText?: string
    /** Options fetched for the typed query (debounced). An empty query should return a default page. */
    load?: (query: string) => Promise<SelectOption[]>
    /** Label for a value whose option has not been loaded yet. */
    valueLabel?: string
    /** Array model, chips in the trigger. */
    multiple?: boolean
    /** A clear button on the trigger; clearing sets `null` (`[]` with `multiple`). */
    clearable?: boolean
    /** Offer the typed text itself as a value when it matches no option. Implies `searchable`. */
    freeEntry?: boolean
    /** With `freeEntry`: whether the typed (trimmed) text may be used. Default: not blank. */
    validate?: (text: string) => boolean
  }>(),
  { searchable: undefined, searchPlaceholder: 'Search…', emptyText: 'No matches' },
)

const emit = defineEmits<{ 'update:modelValue': [Value | Value[] | null]; change: [] }>()

defineSlots<{
  default?: () => unknown
  /** One option's label block. The check mark / checkbox stay outside it. */
  option?: (p: { option: SelectOption; active: boolean; selected: boolean }) => unknown
  /** The closed trigger's content, single mode. */
  value?: (p: { option: SelectOption | undefined; label: string }) => unknown
  /** In place of "No matches". */
  empty?: (p: { query: string }) => unknown
}>()

const slots = useSlots()
const uid = useId()
const optionId = (i: number) => `${uid}-opt-${i}`
const listId = `${uid}-list`

// ── options ─────────────────────────────────────────────────────────────────

// The label text of an <option>, however its content was authored — a plain string, an
// interpolation, or a mix — flattened to what the user reads.
function optionText(node: VNode): string {
  const c = node.children as unknown
  if (typeof c === 'string') return c
  if (Array.isArray(c)) {
    return c
      .map((x) => (typeof x === 'string' ? x : x && typeof x === 'object' ? optionText(x as VNode) : ''))
      .join('')
  }
  return ''
}

// Walk the slot's vnodes into a flat option list. A v-for arrives as a Fragment whose children
// are the real options; a v-if that is false arrives as a Comment; both are seen through here.
function walk(nodes: VNode[], out: SelectOption[], group?: string) {
  for (const n of nodes) {
    if (!n || n.type === Comment) continue
    if (n.type === Fragment) {
      if (Array.isArray(n.children)) walk(n.children as VNode[], out, group)
      continue
    }
    const p = (n.props ?? {}) as Record<string, unknown>
    if (n.type === 'optgroup') {
      if (Array.isArray(n.children)) walk(n.children as VNode[], out, String(p.label ?? ''))
      continue
    }
    if (n.type === 'option') {
      out.push({
        value: (p.value as Value) ?? '',
        label: optionText(n).trim(),
        disabled: p.disabled != null && p.disabled !== false,
        group,
      })
    }
  }
}

const loaded = ref<SelectOption[]>([])

const options = computed<SelectOption[]>(() => {
  if (props.load) return loaded.value
  if (props.options) return props.options
  const out: SelectOption[] = []
  if (slots.default) walk(slots.default(), out)
  return out
})

const isOff = (o: SelectOption) => !!(o.disabled || o.disabledReason)
const key = (v: Value) => String(v)

// Every option ever seen, so the trigger can still label a pick after a lookup moved on.
const seen = new Map<string, SelectOption>()
watch(
  options,
  (opts) => {
    for (const o of opts) seen.set(key(o.value), o)
  },
  { immediate: true },
)

const values = computed<Value[]>(() => {
  const m = props.modelValue
  if (m === null || m === undefined) return []
  return Array.isArray(m) ? m : [m]
})
const isSelected = (o: SelectOption) => values.value.some((v) => key(v) === key(o.value))

function labelOf(v: Value): string | undefined {
  // Read `options` so the label refreshes when the slot changes; `seen` alone is not reactive.
  const o = options.value.find((x) => key(x.value) === key(v)) ?? seen.get(key(v))
  return o?.label
}

const singleLabel = computed(() => {
  if (props.multiple || !values.value.length) return ''
  return labelOf(values.value[0]) ?? props.valueLabel ?? ''
})
// The chosen option itself, for the #value slot.
const singleOption = computed(() => {
  if (props.multiple || !values.value.length) return undefined
  const k = key(values.value[0])
  return options.value.find((x) => key(x.value) === k) ?? seen.get(k)
})
const hasValue = computed(() => values.value.length > 0)
const showClear = computed(() => props.clearable && hasValue.value && !props.disabled)
const singleDir = computed(() =>
  props.multiple || !values.value.length ? undefined : seen.get(key(values.value[0]))?.dir,
)
const chips = computed(() =>
  props.multiple ? values.value.map((v) => ({ value: v, label: labelOf(v) ?? String(v) })) : [],
)

// ── search ──────────────────────────────────────────────────────────────────
const searching = computed(
  () => props.searchable ?? (!!props.load || !!props.freeEntry || options.value.length >= SEARCH_FROM),
)
const search = ref('')

// Case- and accent-insensitive: "cafe" finds "Café", and Arabic matches with or without its
// short-vowel marks.
const fold = (s: string) => s.normalize('NFD').replace(/\p{M}/gu, '').toLocaleLowerCase()

const results = computed(() => {
  // A lookup's options are already the answer to the query.
  if (props.load || !searching.value) return options.value
  const q = fold(search.value.trim())
  if (!q) return options.value
  return options.value.filter((o) => fold(`${o.label}\n${o.description ?? ''}\n${o.keywords ?? ''}`).includes(q))
})

// The typed text as an option of its own, last. Not offered when an option already IS that
// text (by value or by label): picking the listed one keeps its label and description.
const freeOption = computed<SelectOption | undefined>(() => {
  if (!props.freeEntry) return undefined
  const text = search.value.trim()
  if (!text || !(props.validate ? props.validate(text) : true)) return undefined
  const t = fold(text)
  if (results.value.some((o) => key(o.value) === text || fold(o.label) === t)) return undefined
  return { value: text, label: text, dir: 'auto' }
})

// Everything the keyboard moves over, in order: the results, then the free entry. Indices into
// this are what `active`, the option ids and `choose` use.
const filtered = computed(() => (freeOption.value ? [...results.value, freeOption.value] : results.value))

// Contiguous runs of one group, each rendered as a labelled role=group.
const sections = computed(() => {
  const out: { group?: string; items: { o: SelectOption; i: number }[] }[] = []
  results.value.forEach((o, i) => {
    const last = out[out.length - 1]
    if (last && last.group === o.group) last.items.push({ o, i })
    else out.push({ group: o.group, items: [{ o, i }] })
  })
  return out
})

// ── async lookup ────────────────────────────────────────────────────────────
const lookingUp = ref(false)
const lookupError = ref('')
let lookupSeq = 0
let lookupTimer: number | undefined

function runLookup(q: string, wait: number) {
  if (!props.load) return
  window.clearTimeout(lookupTimer)
  const mine = ++lookupSeq
  lookingUp.value = true
  lookupError.value = ''
  lookupTimer = window.setTimeout(async () => {
    try {
      const res = await props.load!(q)
      if (mine !== lookupSeq) return
      loaded.value = res
      active.value = firstEnabled()
    } catch (e) {
      if (mine !== lookupSeq) return
      lookupError.value = e instanceof Error && e.message ? e.message : 'Could not load options.'
    } finally {
      if (mine === lookupSeq) lookingUp.value = false
    }
  }, wait)
}

watch(search, (q) => {
  if (!open.value) return
  if (props.load) runLookup(q.trim(), DEBOUNCE_MS)
  else active.value = firstEnabled()
})

// ── popover ─────────────────────────────────────────────────────────────────
const root = ref<HTMLElement>()
const button = ref<HTMLButtonElement>()
const panel = ref<HTMLElement>()
const input = ref<HTMLInputElement>()
const open = ref(false)
const active = ref(-1)
const style = ref<Record<string, string>>({})

const GAP = 6
const EDGE = 8

function place(lockWidth = false) {
  const trigger = root.value?.getBoundingClientRect()
  const el = panel.value
  if (!trigger || !el) return
  const vw = document.documentElement.clientWidth
  const vh = document.documentElement.clientHeight
  const minWidth = `${Math.min(trigger.width, vw - 2 * EDGE)}px`
  // Measure at the width the content wants, no wider than the viewport.
  el.style.minWidth = minWidth
  const w = el.offsetWidth
  const h = el.offsetHeight
  const roomBelow = vh - trigger.bottom - GAP
  const roomAbove = trigger.top - GAP
  const goTop = !(roomBelow >= h || roomBelow >= roomAbove)
  let top = goTop ? trigger.top - GAP - h : trigger.bottom + GAP
  top = Math.max(EDGE, Math.min(top, vh - h - EDGE))
  // Start-aligned with the trigger, slid back in when a wide list would run off the edge.
  const left = Math.max(EDGE, Math.min(trigger.left, vw - w - EDGE))
  style.value = {
    top: `${top}px`,
    left: `${left}px`,
    minWidth,
    maxWidth: `${vw - 2 * EDGE}px`,
    // Pin the width once measured, so narrowing the list by typing does not make it jump.
    ...(lockWidth || style.value.width ? { width: `${w}px` } : {}),
  }
}

function firstEnabled(): number {
  const sel = filtered.value.findIndex((o) => isSelected(o) && !isOff(o))
  if (sel >= 0 && !search.value) return sel
  return filtered.value.findIndex((o) => !isOff(o))
}

async function show(initial = '') {
  if (props.disabled) return
  if (!props.load && !props.freeEntry && !options.value.length) return
  style.value = { top: '-9999px', left: '-9999px' }
  search.value = initial
  open.value = true
  if (props.load) runLookup(initial, initial ? DEBOUNCE_MS : 0)
  // Open ONTO the current choice, so the first arrow-key press moves from where you are.
  active.value = firstEnabled()
  await nextTick()
  // A lookup's list changes size as answers come in; only a fixed list gets its width pinned.
  place(!props.load)
  if (searching.value) input.value?.focus()
  scrollActiveIntoView()
}

function close(refocus = false) {
  open.value = false
  active.value = -1
  window.clearTimeout(lookupTimer)
  lookupSeq++
  lookingUp.value = false
  if (refocus) button.value?.focus()
}

function coerce(v: Value): Value {
  return props.modelModifiers?.number ? Number(v) : v
}

function choose(i: number) {
  const opt = filtered.value[i]
  if (!opt || isOff(opt)) return
  seen.set(key(opt.value), opt)
  // A used free entry is spent: with `multiple` the list stays open, and would offer it again.
  if (opt === freeOption.value) search.value = ''
  const v = coerce(opt.value)
  if (props.multiple) {
    const next = isSelected(opt) ? values.value.filter((x) => key(x) !== key(v)) : [...values.value, v]
    emit('update:modelValue', next)
    emit('change')
    active.value = i
    return
  }
  close(true)
  if (values.value.length && key(v) === key(values.value[0])) return
  emit('update:modelValue', v)
  emit('change')
}

function clear() {
  if (props.disabled || !hasValue.value) return
  emit('update:modelValue', props.multiple ? [] : null)
  emit('change')
  button.value?.focus()
}

function removeChip(v: Value) {
  emit('update:modelValue', values.value.filter((x) => key(x) !== key(v)))
  emit('change')
}

// Skip disabled options when moving, so the highlight never lands somewhere Enter would refuse.
function move(delta: number) {
  const opts = filtered.value
  if (!opts.length) return
  let i = active.value
  for (let step = 0; step < opts.length; step++) {
    i = (i + delta + opts.length) % opts.length
    if (!isOff(opts[i])) break
  }
  active.value = i
  scrollActiveIntoView()
}

async function scrollActiveIntoView() {
  await nextTick()
  panel.value?.querySelector('[data-active="true"]')?.scrollIntoView({ block: 'nearest' })
}

// Type a few letters to jump to a matching option, the way a native select does — for lists
// short enough to have no search box. The buffer clears itself after a pause.
let typeahead = ''
let typeaheadTimer: number | undefined
function onType(k: string) {
  typeahead += k.toLowerCase()
  window.clearTimeout(typeaheadTimer)
  typeaheadTimer = window.setTimeout(() => (typeahead = ''), 600)
  const i = filtered.value.findIndex((o) => !isOff(o) && o.label.toLowerCase().startsWith(typeahead))
  if (i < 0) return
  if (open.value) {
    active.value = i
    scrollActiveIntoView()
  } else if (!props.multiple) {
    choose(i)
  }
}

// Keys shared by the trigger and the search input.
function navKey(e: KeyboardEvent): boolean {
  switch (e.key) {
    case 'ArrowDown':
      e.preventDefault()
      open.value ? move(1) : show()
      return true
    case 'ArrowUp':
      e.preventDefault()
      open.value ? move(-1) : show()
      return true
    case 'Enter':
      if (!open.value) return false
      e.preventDefault()
      choose(active.value)
      return true
    case 'Escape':
      if (!open.value) return false
      e.preventDefault()
      e.stopPropagation()
      close(true)
      return true
    case 'Tab':
      close()
      return false
  }
  return false
}

function onTriggerKey(e: KeyboardEvent) {
  if (navKey(e)) return
  switch (e.key) {
    case 'Home':
    case 'End':
      if (open.value) {
        e.preventDefault()
        active.value = e.key === 'Home' ? -1 : 0
        move(e.key === 'Home' ? 1 : -1)
      }
      return
    case ' ':
      e.preventDefault()
      open.value ? choose(active.value) : show()
      return
    case 'Backspace':
      if (props.multiple && values.value.length) {
        e.preventDefault()
        removeChip(values.value[values.value.length - 1])
      } else if (props.clearable && hasValue.value && !open.value) {
        e.preventDefault()
        clear()
      }
      return
    case 'Delete':
      if (props.clearable && hasValue.value && !open.value) {
        e.preventDefault()
        clear()
      }
      return
  }
  if (e.key.length === 1 && !e.metaKey && !e.ctrlKey && !e.altKey) {
    // With a search box, the first letter typed on the closed trigger starts the search.
    if (!open.value && searching.value) {
      e.preventDefault()
      show(e.key)
    } else {
      onType(e.key)
    }
  }
}

function onSearchKey(e: KeyboardEvent) {
  navKey(e)
}

function toggle() {
  open.value ? close() : show()
}

function onDocPointer(e: PointerEvent) {
  const t = e.target as Node
  if (root.value?.contains(t) || panel.value?.contains(t)) return
  close()
}
function onReflow() {
  if (open.value) place()
}

// A lookup's answers change the list's height; keep it attached to the trigger.
watch(filtered, async () => {
  if (!open.value) return
  await nextTick()
  place()
})

onMounted(() => {
  document.addEventListener('pointerdown', onDocPointer)
  window.addEventListener('scroll', onReflow, true)
  window.addEventListener('resize', onReflow)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointer)
  window.removeEventListener('scroll', onReflow, true)
  window.removeEventListener('resize', onReflow)
  window.clearTimeout(typeaheadTimer)
  window.clearTimeout(lookupTimer)
})
</script>

<template>
  <div ref="root" class="relative" :class="fit && 'w-max max-w-full'">
    <button
      :id="id"
      ref="button"
      type="button"
      class="field flex items-center text-start"
      :class="[selectClass, multiple && chips.length && 'flex-wrap gap-1 py-1', showClear ? 'pr-14' : 'pr-9']"
      :disabled="disabled"
      role="combobox"
      aria-haspopup="listbox"
      :aria-controls="open ? listId : undefined"
      :aria-label="ariaLabel"
      :aria-expanded="open"
      :aria-required="required || undefined"
      :aria-activedescendant="open && !searching && active >= 0 ? optionId(active) : undefined"
      @click="toggle"
      @keydown="onTriggerKey"
    >
      <template v-if="multiple && chips.length">
        <span
          v-for="c in chips"
          :key="String(c.value)"
          class="inline-flex max-w-full items-center gap-1 rounded-md py-0.5 pl-1.5 pr-1 text-xs"
          :style="{ background: 'var(--surface-raised)', border: '1px solid var(--border)' }"
        >
          <span class="truncate">{{ c.label }}</span>
          <!-- Not a button (buttons cannot nest); the keyboard path is the list or Backspace. -->
          <span
            class="subtle rounded hover:text-[var(--text)]"
            aria-hidden="true"
            title="Remove"
            @click.stop="removeChip(c.value)"
          >
            <AppIcon name="x" class="size-3" />
          </span>
        </span>
      </template>

      <!-- With `fit`, every label is stacked invisibly in the same grid cell, so the trigger
           takes the width of the widest one without measuring anything in script. -->
      <span v-else class="grid min-w-0 flex-1">
        <span
          v-if="$slots.value && (singleOption || singleLabel)"
          class="col-start-1 row-start-1 flex min-w-0 items-center gap-2 truncate"
        >
          <slot name="value" :option="singleOption" :label="singleLabel" />
        </span>
        <span
          v-else
          class="col-start-1 row-start-1 truncate"
          :class="!singleLabel && 'text-[var(--text-subtle)]'"
          :dir="singleDir"
        >
          {{ singleLabel || placeholder || '\u00a0' }}
        </span>
        <template v-if="fit">
          <!-- A lookup's options are whatever the last query returned; sizing to them would
               make the trigger change width on every search. It sizes to what it shows. -->
          <span
            v-for="(o, i) in load ? [] : options"
            :key="i"
            class="invisible col-start-1 row-start-1 h-0 overflow-hidden whitespace-nowrap"
            aria-hidden="true"
          >
            {{ o.label }}
          </span>
          <span
            v-if="placeholder"
            class="invisible col-start-1 row-start-1 h-0 overflow-hidden whitespace-nowrap"
            aria-hidden="true"
          >
            {{ placeholder }}
          </span>
        </template>
      </span>

      <span v-if="multiple && chips.length === 0" class="text-[var(--text-subtle)]">
        {{ placeholder || '\u00a0' }}
      </span>
    </button>

    <!-- A sibling of the trigger, not inside it: buttons cannot nest. Out of the tab order
         because Delete/Backspace on the trigger already clears; the pointer needs a target. -->
    <button
      v-if="showClear"
      type="button"
      tabindex="-1"
      class="subtle absolute inset-y-0 right-8 my-auto grid size-5 place-items-center rounded hover:bg-[var(--surface-sunken)] hover:text-[var(--text)]"
      aria-label="Clear"
      title="Clear"
      @click="clear"
    >
      <AppIcon name="x" class="size-3.5" />
    </button>

    <span
      class="pointer-events-none absolute inset-y-0 right-0 grid w-9 place-items-center text-[var(--text-subtle)] transition-transform"
      :class="[open && 'rotate-180', disabled && 'opacity-55']"
      aria-hidden="true"
    >
      <AppIcon name="chevronDown" class="size-4" />
    </span>

    <Teleport to="body">
      <Transition
        enter-active-class="transition duration-100 ease-out"
        enter-from-class="opacity-0 -translate-y-1"
        leave-active-class="transition duration-75 ease-in"
        leave-to-class="opacity-0"
      >
        <div
          v-if="open"
          ref="panel"
          class="fixed z-40 flex w-max flex-col overflow-hidden rounded-xl shadow-[var(--shadow-overlay)]"
          :style="{ ...style, background: 'var(--surface-overlay)', border: '1px solid var(--border)' }"
        >
          <div v-if="searching" class="border-b p-1.5" :style="{ borderColor: 'var(--border)' }">
            <div class="relative">
              <AppIcon
                name="search"
                class="subtle pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2"
              />
              <input
                ref="input"
                v-model="search"
                type="text"
                class="field py-1.5 pl-8 text-sm"
                :placeholder="searchPlaceholder"
                role="combobox"
                aria-autocomplete="list"
                :aria-controls="listId"
                aria-expanded="true"
                :aria-label="searchPlaceholder"
                :aria-activedescendant="active >= 0 ? optionId(active) : undefined"
                data-cursor="text"
                autocomplete="off"
                spellcheck="false"
                @keydown="onSearchKey"
              />
            </div>
          </div>

          <div
            :id="listId"
            class="max-h-72 overflow-auto p-1"
            role="listbox"
            :aria-multiselectable="multiple || undefined"
            :aria-busy="lookingUp || undefined"
          >
            <div
              v-for="(s, si) in sections"
              :key="si"
              :role="s.group ? 'group' : undefined"
              :aria-labelledby="s.group ? `${uid}-g${si}` : undefined"
            >
              <div
                v-if="s.group"
                :id="`${uid}-g${si}`"
                class="eyebrow px-2.5 pb-1 pt-2"
                role="presentation"
              >
                {{ s.group }}
              </div>
              <div
                v-for="{ o, i } in s.items"
                :id="optionId(i)"
                :key="i"
                :data-active="i === active"
                role="option"
                :aria-selected="isSelected(o)"
                :aria-disabled="isOff(o) || undefined"
                class="flex items-start gap-2 rounded-lg px-2.5 py-1.5 text-sm"
                :class="[
                  isOff(o)
                    ? 'cursor-default text-[var(--text-subtle)]'
                    : i === active
                      ? 'cursor-pointer bg-[var(--surface-sunken)]'
                      : 'cursor-pointer',
                ]"
                :title="o.disabledReason"
                @mouseenter="!isOff(o) && (active = i)"
                @mousedown.prevent
                @click="choose(i)"
              >
                <span v-if="multiple" class="mt-0.5 grid size-3.5 shrink-0 place-items-center rounded border"
                  :style="{
                    borderColor: isSelected(o) ? 'var(--accent)' : 'var(--border-strong)',
                    background: isSelected(o) ? 'var(--accent)' : 'transparent',
                    color: 'var(--accent-contrast)',
                  }"
                  aria-hidden="true"
                >
                  <AppIcon v-if="isSelected(o)" name="check" class="size-2.5" />
                </span>
                <span v-if="$slots.option" class="flex min-w-0 flex-1 flex-col">
                  <slot name="option" :option="o" :active="i === active" :selected="isSelected(o)" />
                  <!-- The reason a row is off is the component's to say, whatever the row looks like. -->
                  <span v-if="o.disabledReason" class="subtle text-xs italic">{{ o.disabledReason }}</span>
                </span>
                <template v-else>
                  <span class="flex min-w-0 flex-1 flex-col">
                    <span class="truncate" :dir="o.dir">{{ o.label }}</span>
                    <span
                      v-if="o.disabledReason || o.description"
                      class="text-xs"
                      :class="o.disabledReason ? 'subtle italic' : 'muted'"
                    >
                      {{ o.disabledReason || o.description }}
                    </span>
                  </span>
                  <span v-if="o.hint" class="subtle mt-0.5 shrink-0 font-mono text-xs tabular-nums">{{ o.hint }}</span>
                </template>
                <!-- The current choice is marked, the one thing a fixed list has that a combobox does not. -->
                <AppIcon
                  v-if="!multiple && isSelected(o) && !isOff(o)"
                  name="check"
                  class="mt-0.5 size-3.5 shrink-0 text-[var(--accent-text)]"
                />
              </div>
            </div>

            <div v-if="lookingUp && !results.length" class="subtle flex items-center gap-2 px-2.5 py-1.5 text-sm" role="status">
              <span class="size-3 animate-spin rounded-full border-2 border-current border-t-transparent" aria-hidden="true" />
              Searching…
            </div>
            <div v-else-if="lookupError" class="px-2.5 py-1.5 text-sm" role="alert" :style="{ color: 'var(--danger)' }">
              {{ lookupError }}
            </div>
            <div v-else-if="!results.length" class="subtle px-2.5 py-1.5 text-sm" role="status">
              <slot name="empty" :query="search.trim()">{{ emptyText }}</slot>
            </div>

            <div
              v-if="freeOption"
              :id="optionId(results.length)"
              :data-active="results.length === active"
              role="option"
              :aria-selected="false"
              class="mt-0.5 flex cursor-pointer items-center gap-2 rounded-lg border-t px-2.5 py-1.5 text-sm"
              :class="results.length === active && 'bg-[var(--surface-sunken)]'"
              :style="{ borderColor: results.length ? 'var(--border)' : 'transparent' }"
              @mouseenter="active = results.length"
              @mousedown.prevent
              @click="choose(results.length)"
            >
              <AppIcon name="plus" class="subtle size-3.5 shrink-0" />
              <span class="min-w-0 truncate">Use “<span class="font-medium" dir="auto">{{ freeOption.label }}</span>”</span>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>
