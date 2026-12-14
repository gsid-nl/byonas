<script setup lang="ts">
import MeterBar from './components/MeterBar.vue'
import { bytes } from './format'

// How full a pool or filesystem is: a bar, and the numbers under it.
defineProps<{ label: string; percent: number; size: number }>()
</script>

<template>
  <MeterBar :value="percent" :label="`${label} used`" :full="80">{{ percent }}% of {{ bytes(size) }} used</MeterBar>
</template>
