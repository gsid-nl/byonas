<script setup lang="ts">
import { computed, ref } from 'vue'
import { Info, TriangleAlert } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Unauthorized } from './api'
import { useLive } from './live'
import { attention, hiddenCount, hide, hideAll, isHidden, notes, refresh, show, showAll, shownNotes } from './notes'

// The notes button: what needs attention and what is good to know, hidden
// notes included, so a note hidden on the overview can be brought back. It
// keeps up with the overview on every page.

const emit = defineEmits<{ overview: []; unauthorized: [] }>()
const open = ref(false)

const count = computed(() => attention.value.length + shownNotes.value.length)
const label = computed(() => {
  if (attention.value.length) return `${attention.value.length} need${attention.value.length === 1 ? 's' : ''} attention`
  if (count.value) return `${count.value} note${count.value === 1 ? '' : 's'}`
  return 'Notes'
})

useLive(async () => {
  try {
    await refresh()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    // Otherwise the pages show what is wrong.
  }
}, 15_000)

function toOverview() {
  open.value = false
  emit('overview')
}

const link = 'h-auto p-0 text-xs'
</script>

<template>
  <Popover v-model:open="open">
    <PopoverTrigger
      :class="[
        'relative inline-flex size-9 items-center justify-center rounded-lg hover:bg-muted aria-expanded:bg-muted',
        attention.length ? 'text-warn' : 'text-muted-foreground hover:text-foreground',
      ]"
      :title="label"
      :aria-label="label"
    >
      <Info class="size-5" aria-hidden="true" />
      <span
        v-if="count"
        :class="[
          'absolute -top-0.5 -right-0.5 inline-flex h-4 min-w-4 items-center justify-center rounded-full px-1 text-[0.65rem] font-bold tabular-nums',
          attention.length ? 'bg-warn text-background' : 'bg-primary text-primary-foreground',
        ]"
        aria-hidden="true"
        >{{ count }}</span
      >
    </PopoverTrigger>
    <PopoverContent align="start" class="max-h-[70vh] w-[min(26rem,calc(100vw-2rem))] overflow-y-auto p-4">
      <template v-if="attention.length">
        <h2 class="mb-2 flex items-center gap-1.5 text-sm font-semibold text-warn"><TriangleAlert class="size-4" aria-hidden="true" /> Needs attention</h2>
        <ul class="mb-3 divide-y text-sm">
          <li v-for="a in attention" :key="a" class="py-2">{{ a }}</li>
        </ul>
      </template>
      <div class="mb-1 flex items-baseline justify-between gap-4">
        <h2 class="text-sm font-semibold">Good to know</h2>
        <Button v-if="hiddenCount" variant="link" :class="link" @click="showAll">Show all</Button>
        <Button v-else-if="notes.length" variant="link" :class="link" @click="hideAll">Hide all</Button>
      </div>
      <ul v-if="notes.length" class="mb-2 divide-y text-sm">
        <li v-for="n in notes" :key="n" class="flex items-baseline justify-between gap-4 py-2">
          <span :class="{ 'text-muted-foreground': isHidden(n) }">{{ n }}</span>
          <Button v-if="isHidden(n)" variant="link" :class="link" :aria-label="`Show again: ${n}`" @click="show(n)">Show</Button>
          <Button v-else variant="link" :class="link" :aria-label="`Hide: ${n}`" @click="hide(n)">Hide</Button>
        </li>
      </ul>
      <p v-else class="mb-2 text-sm text-muted-foreground">Nothing to tell right now.</p>
      <div class="border-t pt-2">
        <Button variant="link" :class="link" @click="toOverview">Open the overview</Button>
      </div>
    </PopoverContent>
  </Popover>
</template>
