<script setup lang="ts">
import { useId } from 'vue'

/**
 * A labelled control in a FilterBar: a small quiet label inline before the control.
 *
 * A filter select with no visible label leans on its current value to say what it filters
 * ("Every cluster" works; "50" or "Active" does not), and an sr-only label gives sighted
 * people nothing. A form-style label stacked above every control doubles the bar's height.
 * So: inline, the size of an eyebrow, sitting where the eye reads first.
 *
 * One control: it is a `<label>` wrapping it, so the control's accessible name is the label
 * and clicking the label focuses (or opens) it — no id plumbing for the caller.
 *
 * Several controls that are one filter (since … until, min … max): pass `group`. A `<label>`
 * can only name one control, so this becomes a `role="group"` named by the label, and each
 * control inside still needs its own name (`ariaLabel="Since"`).
 */
defineProps<{ label: string; group?: boolean }>()
const id = useId()
</script>

<template>
  <div v-if="group" class="inline-flex items-center gap-1.5" role="group" :aria-labelledby="id">
    <span :id="id" class="subtle shrink-0 text-xs">{{ label }}</span>
    <slot />
  </div>
  <label v-else class="inline-flex items-center gap-1.5">
    <span class="subtle shrink-0 text-xs">{{ label }}</span>
    <slot />
  </label>
</template>
