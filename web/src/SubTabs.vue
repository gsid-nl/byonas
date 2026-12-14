<script setup lang="ts">
import { go } from './nav'

// The tabs of a page, under its head. A count shows what a tab holds
// without opening it; warn colours it when something there needs a look.

export interface SubTab {
  id: string
  label: string
  count?: number
  warn?: boolean
}

const props = defineProps<{ page: string; tabs: SubTab[]; current: string }>()

function key(e: KeyboardEvent, i: number) {
  let j = i
  if (e.key === 'ArrowRight') j = (i + 1) % props.tabs.length
  else if (e.key === 'ArrowLeft') j = (i - 1 + props.tabs.length) % props.tabs.length
  else return
  e.preventDefault()
  go(props.page, props.tabs[j].id)
  const buttons = (e.currentTarget as HTMLElement).parentElement?.querySelectorAll('button')
  buttons?.[j]?.focus()
}
</script>

<template>
  <!-- Too many tabs for a phone: the row scrolls sideways. -->
  <div class="flex gap-1 overflow-x-auto shadow-[inset_0_-1px_0_var(--border)]" role="tablist">
    <button
      v-for="(t, i) in tabs"
      :key="t.id"
      type="button"
      role="tab"
      data-slot="subtab"
      class="inline-flex shrink-0 items-center gap-2 border-b-2 border-transparent px-3 py-2.5 text-sm font-semibold whitespace-nowrap text-muted-foreground hover:text-foreground aria-selected:border-primary aria-selected:text-foreground"
      :aria-selected="current === t.id"
      :tabindex="current === t.id ? 0 : -1"
      @click="go(page, t.id)"
      @keydown="key($event, i)"
    >
      {{ t.label }}
      <span v-if="t.count" :class="['rounded-full px-1.5 text-xs tabular-nums', t.warn ? 'bg-warn-bg text-warn' : 'bg-muted text-muted-foreground']">{{ t.count }}</span>
    </button>
  </div>
</template>
