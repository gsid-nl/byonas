<script setup lang="ts">
// The name: "byo" (build your own) in the accent colour, "nas" plain.
defineProps<{ large?: boolean }>()
</script>

<template>
  <span :class="['leading-none font-extrabold tracking-tight whitespace-nowrap text-foreground', large ? 'text-5xl' : 'text-2xl']"
    ><span class="text-primary">byo</span>nas</span
  >
</template>
