<script setup lang="ts">
import type { Choice } from './choices'

// What one option is good and bad at.
defineProps<{ choice: Choice; summary?: boolean }>()
</script>

<template>
  <div class="choice-detail">
    <p v-if="summary" class="small"><strong>{{ choice.name }}</strong>: {{ choice.summary }}</p>
    <ul class="pros-cons">
      <li v-for="p in choice.pros" :key="p" class="pro">{{ p }}</li>
      <li v-for="p in choice.cons" :key="p" class="con">{{ p }}</li>
    </ul>
    <p v-if="choice.best" class="small"><span class="muted">Best for:</span> {{ choice.best }}</p>
  </div>
</template>
