<script setup lang="ts" generic="T">
import { computed, ref, useId, useSlots, watch } from 'vue'
import { RouterLink } from 'vue-router'
import type { RouteLocationRaw } from 'vue-router'
import AppIcon from './AppIcon.vue'
import BaseButton from './BaseButton.vue'

/**
 * The one list table. Every list view used to hand-roll this exact markup — card, eyebrow
 * header row, bordered rows, hover surface — so the markup lives once and a view declares
 * columns instead.
 *
 * Cells render the row's field by default; a `#cell-<key>` slot overrides one column
 * (formatting, pills, mono). `#empty` is the view's EmptyState, shown when nothing is loading
 * and there are no rows; the footer stays under it. `#error` replaces the rows when the load
 * failed (bind `@retry` and the default one offers Retry). `#footer` sits inside the card under
 * the rows — the Pager's home.
 *
 * Choices that each fix something a hand-rolled table got wrong:
 *
 * - **Reloading dims, it does not blank.** Swapping the rows for "Loading…" on every filter
 *   keystroke or page turn collapses the page and throws away the scroll position. The old
 *   rows stay, dimmed and `aria-busy`, until the new ones arrive. Only the very first load,
 *   with nothing to show yet, draws placeholder rows — at the table's real shape, so the
 *   layout does not jump when the data lands.
 * - **A row that opens a page is a LINK.** `rowTo` makes the primary column a real
 *   `<RouterLink>` stretched over the whole row, so cmd/ctrl-click and middle-click open a
 *   tab and "copy link" works — none of which a click handler on a `<tr>` can do. Other
 *   links, buttons and checkboxes in the row are lifted above the stretch and stay
 *   clickable. Do not put a second link in the primary column's slot: anchors cannot nest.
 * - **`@row` for rows that do something other than navigate** (open a drawer). Rows only read
 *   as clickable when a handler is attached. Like a link row, the primary column then holds a
 *   real `<button>` stretched over the row, rather than the `<tr>` itself being
 *   `role="button"`: a button row takes every word in it as its name ("web-1 Running Test
 *   Delete"), nests the row's own buttons inside a button, and swallowed its own clicks —
 *   the check for "did this click land on a control?" found the row.
 * - **Sorting is the server's job.** A sortable header emits `sort` (and `update:sort`, so
 *   `v-model:sort` works); the table only draws the arrow. Sorting one cursor page in the
 *   browser would put the wrong rows in the right order. A list the server returns in ONE
 *   order still says which: `sortable: { fixed: 'asc' }` draws the arrow and `aria-sort` on
 *   that column with no button — a header that looks clickable and does nothing is worse
 *   than one that is plainly a label.
 * - **`caption` says how to read the list** ("Ordered by address A→Z; the time shown is not
 *   the order"), between whatever sits above the table and its header, and is the table's
 *   accessible description. `captionHint` adds the caveat most readers can skip ("a value
 *   that can change; a row may repeat across pages") behind an info button: hover shows it,
 *   a click or tap pins it open, and a screen reader hears it as part of the description.
 * - **A list whose default order no column shows** (registration order, an id) needs a way
 *   back to it once a header has been clicked. Bind `@reset-sort` and, while `sort` is set
 *   (and is not `defaultSort`, for a default a column does show), the caption row offers
 *   "Default order" (or `defaultOrder`, naming it). It is its own
 *   event rather than a null on `update:sort`: every `v-model:sort` written before this
 *   assumed a sort is always set. A third click on the header does NOT reset — a header
 *   that cycles through an invisible state cannot be learned by looking at it.
 * - **Selection is keys, not rows.** `v-model:selected` is a Set of `rowKey` values, so it
 *   survives a refetch that hands back new row objects. The header checkbox selects what is
 *   on this page — the only rows the person can see.
 * - **Checkboxes only when you are selecting.** A column of checkboxes on every list is noise
 *   for the nine visits in ten that only read, and it pushes the column you scan by off its
 *   edge. So the column is hidden until a "Select" toggle at the end of the header turns it on
 *   (or the caller does, through `v-model:selecting`). Turning it off CLEARS the selection: a
 *   bulk action must never act on rows that are picked but no longer visibly so. A selection
 *   handed in from outside shows the column regardless, for the same reason.
 * - **Rows can open in place.** An `#expanded="{ row }"` slot gives every row that does not
 *   link a panel under it (a test result, a version history): the row becomes a disclosure
 *   button — `aria-expanded`, Enter/Space — and `v-model:expanded` (a Set of keys, like
 *   selection) says which are open. `expandOne` closes the others, for panels that are each a
 *   whole sub-form. Cell slots also get `expanded` and `toggle` for a chevron of their own.
 *   A long or multi-step sub-form belongs in a Modal instead; this is for what reads best
 *   beside the row it is about.
 * - **`current` marks the row the rest of the page is about** (the node a panel below is
 *   showing, the row being edited): an accent edge and `aria-current`, so the choice is told
 *   to a screen reader and not only drawn.
 *
 * Type, deliberately: digits are tabular so a column of sizes or counts lines up by place
 * value; the primary column (the row's link, or `primary`) is medium weight because it is
 * what the eye runs down; `mono` is set a step larger than the kit's `text-xs` mono so an
 * identifier sits on the same visual size as the sans beside it; an empty cell is a quiet
 * dash, not a full-strength one competing with real values.
 */
export interface Column {
  key: string
  label: string
  /** Extra classes for the body cells of this column (e.g. 'font-mono text-xs'). */
  cellClass?: string
  /** Extra classes for the header cell. */
  headClass?: string
  /** Logical alignment, so it flips in a right-to-left page. Numbers go `end`. */
  align?: 'start' | 'center' | 'end'
  /**
   * px (number), any CSS length (string), `stretch` (takes the slack; one per table, the
   * column a reader scans by), or `auto`/absent (sized to content).
   */
  width?: number | string | 'stretch' | 'auto'
  /**
   * The header becomes a button that emits `sort` with this column's key. `true` toggles
   * asc/desc; `'asc'` or `'desc'` is a column the server sorts only one way (A→Z, largest
   * first), so the arrow never promises a reversal the server will not do.
   * `{ fixed: 'asc' | 'desc' }` is display only: the list IS in this order and cannot be
   * re-sorted, so the arrow and `aria-sort` are drawn with no button and no focus stop.
   * `{ first: 'desc' }` toggles like `true` but starts the other way round: a timestamp or a
   * size column is wanted newest / largest first on the first click.
   */
  sortable?: boolean | 'asc' | 'desc' | { fixed: 'asc' | 'desc' } | { first: 'asc' | 'desc' }
  /** One line with an ellipsis; the full text is the cell's tooltip. */
  truncate?: boolean
  /**
   * With `rowTo`, `@row` or `#expanded`: this column carries the row's link or button. Default:
   * the first column. Keep other controls out of it — anchors and buttons cannot nest.
   */
  link?: boolean
  /** The column the eye runs down: medium weight. Default: the link column, when rows link. */
  primary?: boolean
  /** Identifiers, hashes, addresses: monospaced, optically matched to the sans. */
  mono?: boolean
  /** Below this breakpoint the column is not drawn (put its value in another cell's second line). */
  hideBelow?: 'sm' | 'md' | 'lg' | 'xl'
  /** The header says it only to screen readers ("Actions"). */
  hideLabel?: boolean
  /**
   * Row actions: drawn only for the row under the pointer or holding focus, on devices that
   * can hover. A list of 200 rows each wearing a red Remove is a wall of alarm in which the
   * one row you mean is hard to find; this keeps the colour grammar and shows it where it is
   * aimed. Touch screens, which cannot hover, always see them.
   */
  reveal?: boolean
}

export interface SortState {
  key: string
  dir: 'asc' | 'desc'
}

type Key = string | number

const props = withDefaults(
  defineProps<{
    columns: Column[]
    rows: T[]
    rowKey: (row: T) => Key
    loading?: boolean
    /** A failed load. When set, `#error` (or a plain message) is shown instead of the rows. */
    error?: unknown
    /** Extra classes for one row (e.g. dimming an inert row). */
    rowClass?: (row: T) => string | undefined
    /**
     * Inline style for one row — a computed colour (a tone's edge or tint) that no class can
     * name. A `background` here still gives way to the hover and selection tints.
     */
    rowStyle?: (row: T) => Record<string, string> | undefined
    /** The key of the row the page is currently about: accent edge and `aria-current`. */
    current?: Key | null
    /** With `#expanded`: opening one row closes the others. */
    expandOne?: boolean
    /** Where a row leads. Makes the row a real link; undefined for a row that leads nowhere. */
    rowTo?: (row: T) => RouteLocationRaw | undefined
    /** The current server-side sort, for the header arrow. */
    sort?: SortState | null
    /** With selection on: a row that cannot be picked right now. Say why in one of its cells. */
    isSelectable?: (row: T) => boolean
    /** How many placeholder rows the first load draws. */
    skeletonRows?: number
    /** With selection: draw the built-in Select/Done toggle. Off when the caller has its own. */
    selectToggle?: boolean
    /**
     * A row that does not open or emit: shown, not clickable (a built-in record that has no page
     * of its own). Applies to both `rowTo` and `@row`.
     */
    rowClickable?: (row: T) => boolean
    /** Tighter rows, for a table nested in a panel or showing many short rows. */
    compact?: boolean
    /** No card around it, for a table inside a card that already draws one. */
    plain?: boolean
    /** One quiet line above the header on how to read the list (or the `#caption` slot). */
    caption?: string
    /** A caveat on the caption, behind an info button: hover, or click to pin it open. */
    captionHint?: string
    /** With `@reset-sort`: the name of the order a reset returns to. Default "Default order". */
    defaultOrder?: string
    /**
     * With `@reset-sort`: the order the list is in when nothing has been picked, when a column
     * shows it (Address ↑). At that order the reset is hidden — it would do nothing.
     */
    defaultSort?: SortState | null
    // The three listeners below are declared as props, not emits, because whether one is
    // bound changes what the table draws (clickable rows, a Retry button, the reset), and
    // only a declared prop is reactive. Read off the vnode, a listener bound conditionally
    // (`@row="editable ? open : undefined"`) was never seen after the first render.
    /** Bound: rows are buttons that call it (for rows that do something other than navigate). */
    onRow?: (row: T) => void
    /** Bound: the default error offers Retry. */
    onRetry?: () => void
    /** Bound: while `sort` is set and differs from `defaultSort`, the caption row offers a way back. */
    onResetSort?: () => void
  }>(),
  {
    loading: false,
    error: undefined,
    skeletonRows: 5,
    selectToggle: true,
    compact: false,
    plain: false,
    current: null,
    expandOne: false,
  },
)

const emit = defineEmits<{
  sort: [sort: SortState]
  'update:sort': [sort: SortState]
}>()

/** Selection is on while this is a Set (`v-model:selected`); `undefined` turns it off. */
const selected = defineModel<Set<Key>>('selected')
/** Whether the checkbox column is showing. Local state unless the caller binds it. */
const selecting = defineModel<boolean>('selecting', { default: false })
/** Which rows are open, with `#expanded`. Local state unless the caller binds it. */
const expanded = defineModel<Set<Key>>('expanded', { default: () => new Set<Key>() })

const slots = useSlots()
const captionId = useId()
const hasCaption = computed(() => !!props.caption || !!slots.caption || !!props.captionHint)
const hintOpen = ref(false)

// A table without a row handler must not pretend its rows are buttons.
const clickable = computed(() => !!props.onRow)
const retryable = computed(() => !!props.onRetry)
const sameSort = (a?: SortState | null, b?: SortState | null) => !!a && !!b && a.key === b.key && a.dir === b.dir
const canReset = computed(() => !!props.onResetSort && !!props.sort && !sameSort(props.sort, props.defaultSort))
// Selection is on while `selected` holds a Set; binding `undefined` turns it off, so a caller
// can gate it (on a capability) without a second template branch.
const selectable = computed(() => selected.value !== undefined)

const live = (row: T) => props.rowClickable?.(row) ?? true
const linkOf = (row: T) => (live(row) ? props.rowTo?.(row) : undefined)

// ── expansion ───────────────────────────────────────────────────────────────
// A linking row cannot also be a disclosure: the whole row is already its anchor.
const expandable = (row: T) => !!slots.expanded && live(row) && !linkOf(row)
const isExpanded = (row: T) => expandable(row) && expanded.value.has(props.rowKey(row))
function toggleExpand(row: T) {
  if (!expandable(row)) return
  const k = props.rowKey(row)
  const open = expanded.value.has(k)
  const next = props.expandOne ? new Set<Key>() : new Set(expanded.value)
  if (open) next.delete(k)
  else next.add(k)
  expanded.value = next
}
/** A row that answers a click: it emits, or it opens in place. */
const activates = (row: T) => live(row) && !linkOf(row) && (clickable.value || expandable(row))
const isCurrent = (row: T) => props.current != null && props.rowKey(row) === props.current

// An inline background would beat every class, so a tinted row (a refused audit entry) would
// stop answering hover. It is passed down as a variable instead and drawn by a class, which the
// hover and selection classes then outrank as they would any other background.
function rowStyles(row: T): Record<string, string> {
  const own = { ...props.rowStyle?.(row) }
  const bg = own.background ?? own.backgroundColor
  delete own.background
  delete own.backgroundColor
  return { borderColor: 'var(--border)', ...own, ...(bg ? { '--row-bg': bg } : {}) }
}
const tinted = (row: T) => {
  const st = props.rowStyle?.(row)
  return !!(st?.background ?? st?.backgroundColor)
}
const pad = computed(() => (props.compact ? 'px-3 py-1.5' : 'px-4 py-2.5'))

const linkKey = computed(() => (props.columns.find((c) => c.link) ?? props.columns[0])?.key)
const hasStretch = computed(() => props.columns.some((c) => c.width === 'stretch'))

const checks = computed(() => selectable.value && (selecting.value || (selected.value?.size ?? 0) > 0))
const toggleCell = computed(() => selectable.value && props.selectToggle)
const colspan = computed(
  () => props.columns.length + (checks.value ? 1 : 0) + (toggleCell.value ? 1 : 0),
)

function setSelecting(on: boolean) {
  selecting.value = on
  if (!on && current().size) commit(new Set())
}

function isPrimary(c: Column): boolean {
  if (props.columns.some((x) => x.primary)) return !!c.primary
  return (!!props.rowTo || clickable.value || !!slots.expanded) && c.key === linkKey.value
}

const firstLoad = computed(() => props.loading && props.rows.length === 0 && !props.error)
const showEmpty = computed(() => !props.loading && !props.error && props.rows.length === 0)

function field(row: T, key: string): unknown {
  return (row as Record<string, unknown>)[key]
}

function blank(row: T, key: string): boolean {
  const v = field(row, key)
  return v === null || v === undefined || v === ''
}

function alignClass(c: Column): string {
  return c.align === 'end' ? 'text-end' : c.align === 'center' ? 'text-center' : 'text-start'
}

function widthStyle(c: Column): Record<string, string> | undefined {
  if (c.width === undefined || c.width === 'auto') return undefined
  if (c.width === 'stretch') return { width: '100%', minWidth: '12rem' }
  const w = typeof c.width === 'number' ? `${c.width}px` : c.width
  return { width: w, minWidth: w, maxWidth: w }
}

// Literal class names so Tailwind's scanner finds them.
const hideClass = {
  sm: 'hidden sm:table-cell',
  md: 'hidden md:table-cell',
  lg: 'hidden lg:table-cell',
  xl: 'hidden xl:table-cell',
} as const
const revealClass =
  '[@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-hover/row:opacity-100 [@media(hover:hover)]:focus-within:opacity-100 transition-opacity'

function cellClasses(c: Column): unknown[] {
  return [
    c.hideBelow && hideClass[c.hideBelow],
    c.reveal && revealClass,
    pad.value,
    alignClass(c),
    isPrimary(c) && 'font-medium',
    c.mono && 'font-mono text-[0.8125rem]',
    c.cellClass,
    c.truncate && 'max-w-0 truncate',
    hasStretch.value && c.width !== 'stretch' && !c.truncate && 'whitespace-nowrap',
  ]
}

function cellTitle(c: Column, row: T): string | undefined {
  if (!c.truncate) return undefined
  const v = field(row, c.key)
  return v === null || v === undefined ? undefined : String(v)
}

// ── sort ────────────────────────────────────────────────────────────────────
/** The order a display-only column states, or undefined for a column that can be clicked. */
function shownOrder(c: Column): 'asc' | 'desc' | undefined {
  return typeof c.sortable === 'object' && 'fixed' in c.sortable ? c.sortable.fixed : undefined
}

function ariaSort(c: Column): 'ascending' | 'descending' | 'none' | undefined {
  if (!c.sortable) return undefined
  const shown = shownOrder(c)
  if (shown) return shown === 'asc' ? 'ascending' : 'descending'
  if (props.sort?.key !== c.key) return 'none'
  return props.sort.dir === 'asc' ? 'ascending' : 'descending'
}

function toggleSort(c: Column) {
  if (shownOrder(c)) return
  const fixed = c.sortable === 'asc' || c.sortable === 'desc' ? c.sortable : undefined
  if (fixed && props.sort?.key === c.key) return
  const first = typeof c.sortable === 'object' && 'first' in c.sortable ? c.sortable.first : 'asc'
  const dir: SortState['dir'] =
    fixed ??
    (props.sort?.key === c.key ? (props.sort.dir === 'asc' ? 'desc' : 'asc') : first)
  const next = { key: c.key, dir }
  emit('sort', next)
  emit('update:sort', next)
}

// ── selection ───────────────────────────────────────────────────────────────
// The model only catches up when the parent re-renders, so two picks in one tick (a fast
// double click, a keyboard repeat) would each start from the same stale Set and the first
// would be lost. Writes go through `latest` until the model reflects them.
let latest: Set<Key> | undefined
watch(selected, () => (latest = undefined), { flush: 'sync' })
function current(): Set<Key> {
  return latest ?? selected.value ?? new Set()
}
function commit(next: Set<Key>) {
  latest = next
  selected.value = next
}

const canPick = (row: T) => props.isSelectable?.(row) ?? true
const pickable = computed(() => props.rows.filter(canPick).map(props.rowKey))
const pickedHere = computed(() => pickable.value.filter((k) => selected.value?.has(k)).length)
const allPicked = computed(() => pickable.value.length > 0 && pickedHere.value === pickable.value.length)
const somePicked = computed(() => pickedHere.value > 0 && !allPicked.value)

function isPicked(row: T): boolean {
  return selected.value?.has(props.rowKey(row)) ?? false
}

function togglePick(row: T) {
  if (!canPick(row)) return
  const next = new Set(current())
  const k = props.rowKey(row)
  if (next.has(k)) next.delete(k)
  else next.add(k)
  commit(next)
}

function toggleAll() {
  const next = new Set(current())
  if (allPicked.value) for (const k of pickable.value) next.delete(k)
  else for (const k of pickable.value) next.add(k)
  commit(next)
}

// ── row activation ──────────────────────────────────────────────────────────
// A click that landed on something interactive inside the row belongs to that thing.
function fromControl(e: Event): boolean {
  const t = e.target as Element | null
  return !!t?.closest('a,button,input,select,textarea,label,[role="button"],[role="checkbox"]')
}

function activate(row: T) {
  if (expandable(row)) toggleExpand(row)
  props.onRow?.(row)
}

// The stretched button's ::after covers the row, so clicks anywhere reach it; this catches
// what is left (a cell whose content sits above the stretch) without firing twice.
function onRowClick(e: MouseEvent, row: T) {
  if (!activates(row) || fromControl(e)) return
  activate(row)
}

function errorText(e: unknown): string {
  if (typeof e === 'string' && e) return e
  if (e instanceof Error && e.message) return e.message
  return 'This list could not be loaded.'
}
</script>

<script lang="ts">
/**
 * Identity, for typing: `defineColumns([{ key: 'size', label: 'Size', align: 'end' }])` keeps
 * `'end'` a literal inside a `computed`, where a bare array literal would widen it to `string`
 * and need `as const` on every field.
 */
export function defineColumns(cols: import('./DataTable.vue').Column[]) {
  return cols
}
</script>

<template>
  <!-- An empty page keeps its footer: on a later page the Pager's Prev is the way back. -->
  <div v-if="showEmpty && $slots.empty">
    <slot name="empty" />
    <div v-if="$slots.footer" class="mt-2 px-4">
      <slot name="footer" />
    </div>
  </div>

  <div v-else class="overflow-hidden" :class="!plain && 'card'">
    <!-- Outside the scroller, so it stays readable on a table wider than the screen; tied to
         the table as its description rather than a <caption>, which would scroll with it. -->
    <div
      v-if="hasCaption || canReset"
      class="subtle flex items-start gap-3 border-b text-xs"
      :class="compact ? 'px-3 py-1.5' : 'px-4 py-2'"
      :style="{ borderColor: 'var(--border)' }"
    >
      <!-- The description is the caption and its hint, not the reset button beside them. -->
      <div v-if="hasCaption" :id="captionId" class="min-w-0 flex-1">
        <slot name="caption">{{ caption }}</slot>
        <template v-if="captionHint">
          <button
            type="button"
            class="ms-1 inline-flex size-4 translate-y-0.5 items-center justify-center rounded hover:text-[var(--text)]"
            :title="hintOpen ? undefined : captionHint"
            :aria-expanded="hintOpen"
            aria-label="More about this list"
            @click="hintOpen = !hintOpen"
          >
            <AppIcon name="info" class="size-3.5" />
          </button>
          <span :class="hintOpen ? 'ms-1.5 italic' : 'sr-only'">{{ captionHint }}</span>
        </template>
      </div>
      <button
        v-if="canReset"
        type="button"
        class="ms-auto inline-flex shrink-0 items-center gap-1 whitespace-nowrap hover:text-[var(--text)]"
        @click="onResetSort?.()"
      >
        <AppIcon name="restart" class="size-3" />
        {{ defaultOrder ?? 'Default order' }}
      </button>
    </div>
    <div class="overflow-x-auto">
      <table
        class="w-full text-sm"
        :aria-busy="loading || undefined"
        :aria-describedby="hasCaption ? captionId : undefined"
      >
        <thead>
          <tr class="border-b" :style="{ borderColor: 'var(--border)' }">
            <th v-if="checks" class="w-10 py-2.5 pl-4 pr-0">
              <input
                type="checkbox"
                class="relative z-[1] align-middle accent-[var(--accent)]"
                :checked="allPicked"
                :indeterminate="somePicked"
                :disabled="pickable.length === 0"
                aria-label="Select all rows on this page"
                @change="toggleAll"
              />
            </th>
            <th
              v-for="c in columns"
              :key="c.key"
              scope="col"
              class="eyebrow whitespace-nowrap align-bottom font-medium"
              :class="[pad, alignClass(c), c.hideBelow && hideClass[c.hideBelow], c.headClass]"
              :style="widthStyle(c)"
              :aria-sort="ariaSort(c)"
            >
              <span
                v-if="shownOrder(c)"
                class="inline-flex items-center gap-1 text-[var(--text)]"
                :title="shownOrder(c) === 'asc' ? 'The list is in this order, ascending' : 'The list is in this order, descending'"
              >
                {{ c.label }}
                <AppIcon
                  name="chevronDown"
                  class="size-3 shrink-0"
                  :class="shownOrder(c) === 'asc' && 'rotate-180'"
                  aria-hidden="true"
                />
              </span>
              <button
                v-else-if="c.sortable"
                type="button"
                class="-mx-1 inline-flex items-center gap-1 rounded px-1 uppercase tracking-[inherit] transition hover:text-[var(--text)]"
                :class="sort?.key === c.key && 'text-[var(--text)]'"
                @click="toggleSort(c)"
              >
                {{ c.label }}
                <AppIcon
                  name="chevronDown"
                  class="size-3 shrink-0 transition-transform"
                  :class="[
                    sort?.key === c.key ? 'opacity-100' : 'opacity-0',
                    sort?.key === c.key && sort.dir === 'asc' && 'rotate-180',
                  ]"
                />
              </button>
              <span v-else-if="c.hideLabel" class="sr-only">{{ c.label }}</span>
              <template v-else>{{ c.label }}</template>
            </th>
            <th v-if="toggleCell" class="w-px whitespace-nowrap py-1.5 pl-0 pr-2 text-end align-bottom">
              <button
                type="button"
                class="rounded-md border px-1.5 py-0.5 text-[11px] font-medium transition hover:text-[var(--text)]"
                :class="checks ? 'text-[var(--accent-text)]' : 'subtle hover:bg-[var(--surface-sunken)]'"
                :style="{
                  borderColor: checks ? 'var(--accent)' : 'var(--border)',
                  background: checks ? 'var(--accent-soft)' : undefined,
                }"
                :aria-pressed="checks"
                @click="setSelecting(!checks)"
              >
                {{ checks ? 'Done' : 'Select' }}
              </button>
            </th>
          </tr>
        </thead>

        <tbody v-if="error">
          <tr>
            <td :colspan="colspan" class="px-4 py-6">
              <slot name="error" :error="error">
                <div class="flex flex-wrap items-center gap-3">
                  <p class="text-sm" role="alert" :style="{ color: 'var(--danger)' }">{{ errorText(error) }}</p>
                  <BaseButton v-if="retryable" size="xs" :loading="loading" @click="onRetry?.()">Retry</BaseButton>
                </div>
              </slot>
            </td>
          </tr>
        </tbody>

        <!-- First load: placeholder rows at the table's real shape. -->
        <tbody v-else-if="firstLoad" aria-hidden="true">
          <tr
            v-for="i in skeletonRows"
            :key="i"
            class="border-b last:border-0"
            :style="{ borderColor: 'var(--border)' }"
          >
            <td v-if="checks" class="py-3 pl-4 pr-0" />
            <td
              v-for="c in columns"
              :key="c.key"
              class="px-4 py-3"
              :class="[alignClass(c), c.hideBelow && hideClass[c.hideBelow]]"
            >
              <span
                class="skeleton inline-block h-3"
                :style="{ width: `${40 + ((i * 7 + c.key.length * 13) % 45)}%` }"
              />
            </td>
            <td v-if="toggleCell" />
          </tr>
        </tbody>

        <tbody v-else-if="rows.length === 0">
          <tr>
            <td :colspan="colspan" class="muted px-4 py-6 text-center text-sm">Nothing to show.</td>
          </tr>
        </tbody>

        <tbody v-else class="tabular-nums leading-5 transition-opacity" :class="loading && 'opacity-55'">
          <template v-for="row in rows" :key="rowKey(row)">
          <tr
            class="group/row border-b transition last:border-0"
            :class="[
              (activates(row) || linkOf(row)) && 'cursor-pointer hover:bg-[var(--surface-sunken)]',
              (activates(row) || linkOf(row)) && 'relative',
              tinted(row) && 'bg-[var(--row-bg)]',
              ((checks && isPicked(row)) || isCurrent(row)) && 'bg-[var(--accent-soft)]',
              isCurrent(row) && 'shadow-[inset_2px_0_0_var(--accent)] rtl:shadow-[inset_-2px_0_0_var(--accent)]',
              isExpanded(row) && 'border-b-0 bg-[var(--surface-sunken)]',
              rowClass?.(row),
            ]"
            :style="rowStyles(row)"
            :aria-current="isCurrent(row) ? 'true' : undefined"
            @click="onRowClick($event, row)"
          >
            <td v-if="checks" class="w-10 py-2.5 pl-4 pr-0">
              <input
                type="checkbox"
                class="relative z-[1] align-middle accent-[var(--accent)]"
                :checked="isPicked(row)"
                :disabled="!canPick(row)"
                aria-label="Select row"
                @change="togglePick(row)"
              />
            </td>
            <td
              v-for="c in columns"
              :key="c.key"
              :class="[
                cellClasses(c),
                (linkOf(row) || activates(row)) &&
                  c.key !== linkKey &&
                  '[&_:is(a,button,input,select,textarea,[role=button])]:relative [&_:is(a,button,input,select,textarea,[role=button])]:z-[1]',
              ]"
              :title="cellTitle(c, row)"
            >
              <!-- The stretched link: its ::after covers the row (the <tr> is the positioned
                   ancestor), so the whole row is one real anchor. -->
              <RouterLink
                v-if="linkOf(row) && c.key === linkKey"
                :to="linkOf(row)!"
                class="rounded-sm after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-[var(--accent)]"
              >
                <slot :name="`cell-${c.key}`" :row="row" :expanded="isExpanded(row)" :toggle="() => toggleExpand(row)"><span v-if="blank(row, c.key)" class="subtle font-normal">—</span><template v-else>{{ field(row, c.key) }}</template></slot>
              </RouterLink>
              <button
                v-else-if="activates(row) && c.key === linkKey"
                type="button"
                class="rounded-sm text-start font-[inherit] after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-[var(--accent)]"
                :aria-expanded="expandable(row) ? isExpanded(row) : undefined"
                @click="activate(row)"
              >
                <slot :name="`cell-${c.key}`" :row="row" :expanded="isExpanded(row)" :toggle="() => toggleExpand(row)"><span v-if="blank(row, c.key)" class="subtle font-normal">—</span><template v-else>{{ field(row, c.key) }}</template></slot>
              </button>
              <slot v-else :name="`cell-${c.key}`" :row="row" :expanded="isExpanded(row)" :toggle="() => toggleExpand(row)"><span v-if="blank(row, c.key)" class="subtle font-normal">—</span><template v-else>{{ field(row, c.key) }}</template></slot>
            </td>
            <td v-if="toggleCell" />
          </tr>
          <!-- The panel continues the row it belongs to: same sunken surface, no rule between. -->
          <tr
            v-if="isExpanded(row)"
            class="border-b last:border-0"
            :style="{ borderColor: 'var(--border)', background: 'var(--surface-sunken)' }"
          >
            <td :colspan="colspan" class="px-4 pb-4 pt-1">
              <slot name="expanded" :row="row" :close="() => toggleExpand(row)" />
            </td>
          </tr>
          </template>
        </tbody>
      </table>
    </div>

    <div v-if="$slots.footer" class="border-t px-4 py-2" :style="{ borderColor: 'var(--border)' }">
      <slot name="footer" />
    </div>
  </div>
</template>
