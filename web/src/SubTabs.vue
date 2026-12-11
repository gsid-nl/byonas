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
  <div class="subtabs" role="tablist">
    <button
      v-for="(t, i) in tabs"
      :key="t.id"
      type="button"
      role="tab"
      class="subtab"
      :aria-selected="current === t.id"
      :tabindex="current === t.id ? 0 : -1"
      @click="go(page, t.id)"
      @keydown="key($event, i)"
    >
      {{ t.label }}
      <span v-if="t.count" :class="['subtab__count', { 'subtab__count--warn': t.warn }]">{{ t.count }}</span>
    </button>
  </div>
</template>
