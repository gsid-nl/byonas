<script setup lang="ts">
import { bytes } from './format'

// How full a pool or filesystem is: a bar, and the numbers under it.
defineProps<{ label: string; percent: number; size: number }>()
const FULL = 80
</script>

<template>
  <div class="meter">
    <div class="bar" role="meter" :aria-valuenow="percent" aria-valuemin="0" aria-valuemax="100" :aria-label="`${label} used`">
      <div :class="['bar__fill', { 'bar__fill--full': percent >= FULL }]" :style="{ width: `${percent}%` }" />
    </div>
    <span class="bar__text">{{ percent }}% of {{ bytes(size) }} used</span>
  </div>
</template>
