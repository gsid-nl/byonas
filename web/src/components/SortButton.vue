<script setup lang="ts">
import { ArrowDown, ArrowUp, ArrowUpDown } from '@lucide/vue'

// A column head that sorts the table; the arrow shows the order in use.
defineProps<{ active: boolean; desc: boolean }>()
</script>

<template>
  <button type="button" data-slot="sort" class="-mx-1 inline-flex items-center gap-1 rounded px-1 uppercase hover:text-foreground">
    <slot />
    <ArrowDown v-if="active && desc" class="size-3" aria-hidden="true" />
    <ArrowUp v-else-if="active" class="size-3" aria-hidden="true" />
    <ArrowUpDown v-else class="size-3 opacity-40" aria-hidden="true" />
  </button>
</template>
