<script setup lang="ts">
// A labelled control: the label above it, a hint under it. The label wraps
// the control, so a click on the text reaches it.
defineProps<{ label: string; hint?: string }>()
</script>

<template>
  <label class="grid min-w-0 gap-1.5 text-sm font-medium">
    <span>{{ label }}</span>
    <slot />
    <span v-if="hint || $slots.hint" class="text-xs font-normal text-muted-foreground"><slot name="hint">{{ hint }}</slot></span>
  </label>
</template>
