<script setup lang="ts">
import { computed, ref, type Directive } from 'vue'
import AppIcon from './AppIcon.vue'
import BaseButton from './BaseButton.vue'
import DropdownMenu from './DropdownMenu.vue'
import type { IconName } from '../lib/icons'

/**
 * What you can do to one row: a verb or two inline, the rest behind a kebab.
 *
 * Every row that carried all of its actions as buttons — Roles, Email, Password, Disable,
 * Delete — turned a list of ten into fifty controls with a red one on every line, and the eye
 * could no longer find the row it came for. Here the actions marked `inline` stay buttons (the
 * one or two that are the reason people open the list) and everything else folds into the
 * menu, still coloured by what it costs: caution amber for what can be undone, danger red for
 * what cannot. On a phone the inline buttons fold in as well — two taps, but the row's name
 * stays on screen instead of being squeezed out by its own buttons.
 *
 * `run` may return a promise: the inline button spins until it settles, and the row cannot be
 * acted on twice meanwhile. Confirmation is the caller's job (`await confirm(...)` inside
 * `run`), because only the caller knows which actions have earned one.
 *
 * Keyboard: the kebab is a menu button; opening it puts focus on the first item, arrows move,
 * Escape closes and returns to the kebab.
 */
export interface RowAction {
  /** v-for key. Default: the label. */
  id?: string
  label: string
  icon?: IconName
  /** What it costs. `caution` stops or changes something recoverably; `danger` destroys. */
  intent?: 'primary' | 'secondary' | 'ghost' | 'caution' | 'danger'
  /** A button on the row (from md up) rather than an item in the menu. */
  inline?: boolean
  /** Not offered at all: the state does not allow it, or this person may not. */
  hidden?: boolean
  disabled?: boolean
  /** Why it is disabled, or what it does: the tooltip. */
  title?: string
  run: () => unknown
}

const props = withDefaults(
  defineProps<{
    actions: RowAction[]
    /** The row's name, for the kebab's accessible name: "More actions for web-1". */
    name?: string
    /** Everything in the menu, even on wide screens: for a row with no room for buttons. */
    menuOnly?: boolean
  }>(),
  { menuOnly: false },
)

const shown = computed(() => props.actions.filter((a) => !a.hidden))
const inline = computed(() => (props.menuOnly ? [] : shown.value.filter((a) => a.inline)))
const folded = computed(() => (props.menuOnly ? shown.value : shown.value.filter((a) => !a.inline)))
const keyOf = (a: RowAction) => a.id ?? a.label

const wrap = ref<HTMLElement>()
const busy = ref<string | null>(null)

// A menu item disappears the moment it is chosen. If it still held focus, a dialog the action
// opens would have nothing to hand focus back to on close, and the keyboard user would land at
// the top of the page. So focus goes back to the kebab first.
function fromMenu(a: RowAction) {
  wrap.value?.querySelector<HTMLElement>('[aria-haspopup="menu"]')?.focus({ preventScroll: true })
  void run(a)
}
async function run(a: RowAction) {
  if (a.disabled || busy.value) return
  busy.value = keyOf(a)
  try {
    await a.run()
  } finally {
    busy.value = null
  }
}

const toneStyle = (a: RowAction) =>
  a.intent === 'danger'
    ? { color: 'var(--danger)' }
    : a.intent === 'caution'
      ? { color: 'var(--warn)' }
      : undefined

// Items folded in only on a phone are display:none on a wide screen; arrows must skip them.
const items = (el: Element) =>
  [...el.querySelectorAll<HTMLElement>('[role="menuitem"]:not([disabled])')].filter(
    (i) => i.getClientRects().length > 0,
  )

// The item list exists only while the menu is open, so mounting IS opening.
const vFocusFirst: Directive<HTMLElement> = {
  mounted: (el) => items(el)[0]?.focus({ preventScroll: true }),
}

function onMenuKey(e: KeyboardEvent) {
  const list = items(e.currentTarget as Element)
  if (!list.length) return
  const i = list.indexOf(document.activeElement as HTMLElement)
  let next = -1
  if (e.key === 'ArrowDown') next = (i + 1) % list.length
  else if (e.key === 'ArrowUp') next = (i - 1 + list.length) % list.length
  else if (e.key === 'Home') next = 0
  else if (e.key === 'End') next = list.length - 1
  else return
  e.preventDefault()
  list[next].focus()
}
</script>

<template>
  <div v-if="shown.length" ref="wrap" class="flex items-center justify-end gap-1">
    <BaseButton
      v-for="a in inline"
      :key="keyOf(a)"
      class="max-md:hidden"
      :intent="a.intent ?? 'ghost'"
      size="xs"
      :title="a.title"
      :disabled="a.disabled || (!!busy && busy !== keyOf(a))"
      :loading="busy === keyOf(a)"
      @click="run(a)"
    >
      <AppIcon v-if="a.icon && busy !== keyOf(a)" :name="a.icon" class="size-3" />
      {{ a.label }}
    </BaseButton>

    <!-- Present below md whenever there is anything at all, since the inline buttons fold in. -->
    <DropdownMenu v-if="folded.length || inline.length" align="right" :class="!folded.length && 'md:hidden'">
      <template #trigger>
        <span
          class="btn btn-ghost btn-xs btn-icon"
          :aria-label="name ? `More actions for ${name}` : 'More actions'"
          title="More actions"
        >
          <AppIcon name="more" class="size-3.5" />
        </span>
      </template>

      <div v-focus-first @keydown="onMenuKey">
        <button
          v-for="a in shown"
          :key="keyOf(a)"
          type="button"
          role="menuitem"
          class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-start text-sm transition hover:bg-[var(--surface-sunken)] focus-visible:bg-[var(--surface-sunken)] focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50"
          :class="a.inline && !menuOnly && 'md:hidden'"
          :style="toneStyle(a)"
          :title="a.title"
          :disabled="a.disabled"
          @click="fromMenu(a)"
        >
          <AppIcon v-if="a.icon" :name="a.icon" class="size-3.5" />
          {{ a.label }}
        </button>
      </div>
    </DropdownMenu>
  </div>
</template>
