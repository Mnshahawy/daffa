<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import AppIcon from './AppIcon.vue'
import { openLayer, trapTab } from '../lib/layers'

/**
 * A themed dialog for forms. The whole thing is a flex column capped at the viewport:
 * the header and footer stay put while the BODY scrolls, so a long form (the role
 * matrix) can never push the title or the Save button off-screen. Confirmations go
 * through ConfirmHost; this is for the flows that carry inputs.
 *
 * The footer slot lives outside the scroll area, so its buttons use the `form=` attribute
 * to submit the form in the body — which is why each caller gives its <form> an id.
 *
 * Focus: opening moves it in — to an `autofocus` element, else the first text field, else the
 * dialog itself — Tab stays inside, and closing hands it back to whatever had it (the button
 * that opened the dialog), so a keyboard user is not dropped at the top of the page. Escape
 * closes it through the layer stack (lib/layers), wherever focus is, and never the dialog under
 * a menu or a confirmation opened from it.
 */
withDefaults(defineProps<{ title: string; description?: string; size?: 'lg' | 'xl' | '2xl' }>(), {
  size: 'lg',
})
const emit = defineEmits<{ close: [] }>()

const maxW = { lg: 'max-w-lg', xl: 'max-w-2xl', '2xl': 'max-w-3xl' }

const panel = ref<HTMLElement>()
let restore: HTMLElement | null = null
let closeLayer: (() => void) | undefined

onMounted(() => {
  restore = document.activeElement instanceof HTMLElement ? document.activeElement : null
  closeLayer = openLayer(() => emit('close'))
  void nextTick(() => {
    const root = panel.value
    if (!root || root.contains(document.activeElement)) return
    const target =
      root.querySelector<HTMLElement>('[autofocus]') ??
      root.querySelector<HTMLElement>(
        '[data-modal-body] :is(input:not([type=radio]):not([type=checkbox]):not([type=hidden]), select, textarea):not([disabled])',
      ) ??
      root
    target.focus({ preventScroll: true })
  })
})

onBeforeUnmount(() => {
  closeLayer?.()
  // Only if focus is still ours to give back — not if something else already took it.
  const active = document.activeElement
  if (restore?.isConnected && (!active || active === document.body || panel.value?.contains(active))) {
    restore.focus({ preventScroll: true })
  }
})

function onKey(e: KeyboardEvent) {
  if (panel.value) trapTab(e, panel.value)
}
</script>

<template>
  <Teleport to="body">
    <Transition
      enter-active-class="transition duration-150 ease-out"
      enter-from-class="opacity-0"
      leave-active-class="transition duration-100 ease-in"
      leave-to-class="opacity-0"
      appear
    >
      <div
        class="fixed inset-0 z-40 grid place-items-center p-4 sm:p-6"
        style="background: color-mix(in oklch, black 45%, transparent)"
        role="dialog"
        aria-modal="true"
        :aria-label="title"
        @keydown="onKey"
        @click.self="emit('close')"
      >
        <div
          ref="panel"
          tabindex="-1"
          class="flex max-h-[calc(100dvh-3rem)] w-full flex-col rounded-xl shadow-[var(--shadow-overlay)] outline-none"
          :class="maxW[size]"
          style="background: var(--surface-overlay); border: 1px solid var(--border)"
        >
          <header class="flex shrink-0 items-start justify-between gap-4 px-5 pb-4 pt-5">
            <div class="min-w-0">
              <h2 class="text-[15px] font-semibold">{{ title }}</h2>
              <p v-if="description" class="muted mt-0.5 text-sm leading-relaxed">{{ description }}</p>
            </div>
            <button
              class="subtle -mr-1 -mt-1 shrink-0 rounded p-1 transition hover:bg-[var(--surface-sunken)] hover:text-[var(--text)]"
              aria-label="Close"
              @click="emit('close')"
            >
              <AppIcon name="x" class="size-4" />
            </button>
          </header>

          <!-- data-modal-body: the scroll container, so a child that has to scroll the
               dialog back to the top (WizardModal, on a step change) can find it. -->
          <div data-modal-body class="min-h-0 flex-1 overflow-y-auto px-5 pb-1">
            <slot />
          </div>

          <footer
            v-if="$slots.footer"
            class="flex shrink-0 items-center justify-end gap-2 border-t px-5 py-4"
            :style="{ borderColor: 'var(--border)' }"
          >
            <slot name="footer" />
          </footer>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
