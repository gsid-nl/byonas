<script setup lang="ts">
// The name: "byo" (build your own) in the accent colour, "nas" plain.
defineProps<{ large?: boolean }>()
</script>

<template>
  <span :class="['brand', { 'brand--large': large }]"><span class="brand__byo">byo</span>nas</span>
</template>
