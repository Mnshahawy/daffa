<script setup lang="ts">
import { useId } from 'vue'

/**
 * On/off for something that takes effect the moment you flip it: "Include deleting" on a
 * list, "Follow" on a log, "Paused" on a monitor.
 *
 * A checkbox says "this will be part of what you submit"; a switch says "this is now on".
 * Using checkboxes for both — which is what every console here did — leaves the person
 * guessing whether ticking the box did anything yet or is waiting for a Save that may not
 * exist. So: Switch for immediate settings and filters; a checkbox stays the right control
 * for picking items (table selection) and for fields in a form that has a submit button.
 *
 * The whole row — track and label — is one `role="switch"` button, so the hit area is the
 * words too, Space and Enter flip it, and a screen reader hears "Include deleting, switch,
 * off". The state is carried by the thumb's position and the track's fill, never by colour
 * alone.
 */
const props = withDefaults(
  defineProps<{
    /** Visible label. Or use the default slot; for no visible label, pass `ariaLabel`. */
    label?: string
    /** A quieter line under the label: what turning it on means. */
    description?: string
    ariaLabel?: string
    disabled?: boolean
    /** `sm` for a filter bar or toolbar; `md` for a settings row. */
    size?: 'sm' | 'md'
  }>(),
  { size: 'sm' },
)

const model = defineModel<boolean>({ default: false })
const emit = defineEmits<{ change: [value: boolean] }>()

const uid = useId()
const descId = `${uid}-desc`
const labelId = `${uid}-label`

function flip() {
  if (props.disabled) return
  model.value = !model.value
  emit('change', model.value)
}
</script>

<template>
  <button
    type="button"
    role="switch"
    :aria-checked="model"
    :aria-label="ariaLabel"
    :aria-labelledby="!ariaLabel && (label || $slots.default) ? labelId : undefined"
    :aria-describedby="description ? descId : undefined"
    :disabled="disabled"
    class="group inline-flex items-start gap-2 rounded-[var(--radius-control)] text-start disabled:cursor-not-allowed disabled:opacity-55"
    :class="size === 'md' ? 'text-sm' : 'text-xs'"
    @click="flip"
  >
    <span
      class="relative inline-flex shrink-0 items-center rounded-full border transition-colors"
      :class="size === 'md' ? 'h-5 w-9' : 'mt-px h-4 w-7'"
      :style="{
        background: model ? 'var(--accent)' : 'var(--surface-sunken)',
        borderColor: model ? 'var(--accent)' : 'var(--border-strong)',
      }"
      aria-hidden="true"
    >
      <span
        class="absolute rounded-full shadow-sm transition-transform"
        :class="[
          size === 'md'
            ? 'left-0.5 size-3.5 rtl:left-auto rtl:right-0.5'
            : 'left-[3px] size-2.5 rtl:left-auto rtl:right-[3px]',
          model
            ? size === 'md'
              ? 'translate-x-4 rtl:-translate-x-4'
              : 'translate-x-2.5 rtl:-translate-x-2.5'
            : 'translate-x-0',
        ]"
        :style="{ background: model ? 'var(--accent-contrast)' : 'var(--text-subtle)' }"
      />
    </span>

    <span v-if="label || $slots.default || description" class="flex min-w-0 flex-col">
      <span
        :id="labelId"
        class="transition-colors"
        :class="model ? 'text-[var(--text)]' : 'muted group-hover:text-[var(--text)]'"
      >
        <slot>{{ label }}</slot>
      </span>
      <span v-if="description" :id="descId" class="subtle mt-0.5 text-xs">{{ description }}</span>
    </span>
  </button>
</template>
