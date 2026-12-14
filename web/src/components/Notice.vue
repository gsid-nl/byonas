<script setup lang="ts">
import { CircleCheck, CircleX, Info, TriangleAlert } from '@lucide/vue'

// A message in a box: something went wrong (bad), needs a look (warn), went
// well (ok), or is worth knowing (info). The icon says the same as the colour.
const props = withDefaults(defineProps<{ kind?: 'ok' | 'warn' | 'bad' | 'info'; title?: string }>(), { kind: 'info' })
const LOOK = {
  ok: ['border-ok/40 bg-ok-bg', 'text-ok', CircleCheck],
  warn: ['border-warn/40 bg-warn-bg', 'text-warn', TriangleAlert],
  bad: ['border-bad/40 bg-bad-bg', 'text-bad', CircleX],
  info: ['bg-muted', 'text-muted-foreground', Info],
} as const
</script>

<template>
  <div :class="['flex gap-3 rounded-lg border p-3 text-sm', LOOK[props.kind][0]]" :role="props.kind === 'bad' ? 'alert' : undefined">
    <component :is="LOOK[props.kind][2]" :class="['mt-px size-4.5 shrink-0', LOOK[props.kind][1]]" aria-hidden="true" />
    <div class="grid min-w-0 flex-1 gap-1.5">
      <p v-if="title" :class="['font-semibold', LOOK[props.kind][1]]">{{ title }}</p>
      <slot />
    </div>
  </div>
</template>
