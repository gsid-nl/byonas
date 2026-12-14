<script setup lang="ts">
// A state as a pill with a dot: text plus colour, never colour alone.
export type StateKind = 'ok' | 'warn' | 'bad' | 'info' | ''
defineProps<{ kind?: StateKind }>()
const KIND: Record<StateKind, string> = {
  ok: 'bg-ok-bg text-ok',
  warn: 'bg-warn-bg text-warn',
  bad: 'bg-bad-bg text-bad',
  info: 'bg-accent text-accent-foreground',
  '': 'bg-muted text-muted-foreground',
}
</script>

<template>
  <span
    :class="[
      'inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-semibold whitespace-nowrap before:size-1.5 before:rounded-full before:bg-current',
      KIND[kind ?? ''],
    ]"
    ><slot
  /></span>
</template>
