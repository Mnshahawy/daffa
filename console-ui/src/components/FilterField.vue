<script setup lang="ts">
/**
 * A labelled control in a FilterBar: a small quiet label inline before the control.
 *
 * A filter select with no visible label leans on its current value to say what it filters
 * ("Every cluster" works; "50" or "Active" does not), and an sr-only label gives sighted
 * people nothing. A form-style label stacked above every control doubles the bar's height.
 * So: inline, the size of an eyebrow, sitting where the eye reads first.
 *
 * It is a `<label>` wrapping the control, so the control's accessible name is the label and
 * clicking the label focuses (or opens) it — no id plumbing for the caller. For a control
 * that must stay unlabelled visually, give the control an `aria-label` and skip this.
 */
defineProps<{ label: string }>()
</script>

<template>
  <label class="inline-flex items-center gap-1.5">
    <span class="subtle shrink-0 text-xs">{{ label }}</span>
    <slot />
  </label>
</template>
