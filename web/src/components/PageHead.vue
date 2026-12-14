<script setup lang="ts">
// The head of a page: its title, a line or two under it, and its actions,
// which move under the title on a narrow screen.
defineProps<{ title: string }>()
</script>

<template>
  <header class="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
    <div class="grid min-w-0 gap-1">
      <h1 class="text-2xl font-bold tracking-tight">{{ title }}</h1>
      <slot />
    </div>
    <div v-if="$slots.actions" class="flex flex-wrap items-center gap-3">
      <slot name="actions" />
    </div>
  </header>
</template>
