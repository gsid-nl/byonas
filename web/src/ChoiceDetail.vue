<script setup lang="ts">
import { Minus, Plus } from '@lucide/vue'
import type { Choice } from './choices'

// What one option is good and bad at.
defineProps<{ choice: Choice; summary?: boolean }>()
</script>

<template>
  <div class="grid gap-2.5">
    <p v-if="summary" class="text-sm"><strong>{{ choice.name }}</strong>: {{ choice.summary }}</p>
    <ul class="grid gap-1.5 text-sm">
      <li v-for="p in choice.pros" :key="p" class="flex gap-2"><Plus class="mt-0.5 size-3.5 shrink-0 text-ok" aria-label="Good:" />{{ p }}</li>
      <li v-for="p in choice.cons" :key="p" class="flex gap-2"><Minus class="mt-0.5 size-3.5 shrink-0 text-bad" aria-label="Bad:" />{{ p }}</li>
    </ul>
    <p v-if="choice.best" class="text-sm"><span class="text-muted-foreground">Best for:</span> {{ choice.best }}</p>
  </div>
</template>
