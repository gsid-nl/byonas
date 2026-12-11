<script setup lang="ts">
import type { Topic } from './choices'

// The options of one setting side by side, each with what it is good and
// bad at; the one in use is marked. Facts, when given, are numbers for this
// case (how many disks may fail with this pool's disks).
defineProps<{ topic: Topic; current?: string; currentLabel?: string; facts?: Record<string, string[]>; heading?: boolean }>()
</script>

<template>
  <div class="choice-help">
    <h4 v-if="heading" class="eyebrow">{{ topic.title }}</h4>
    <p class="muted small">{{ topic.intro }}</p>
    <div class="choices">
      <section v-for="c in topic.choices" :key="c.value" :class="['choice', { 'choice--current': c.value === current }]">
        <header>
          <strong>{{ c.name }}</strong>
          <span v-if="c.value === current" class="badge info">{{ currentLabel ?? 'current' }}</span>
        </header>
        <p class="muted small">{{ c.summary }}</p>
        <ul v-if="facts?.[c.value]?.length" class="choice__facts">
          <li v-for="f in facts[c.value]" :key="f">{{ f }}</li>
        </ul>
        <ul class="pros-cons">
          <li v-for="p in c.pros" :key="p" class="pro">{{ p }}</li>
          <li v-for="p in c.cons" :key="p" class="con">{{ p }}</li>
        </ul>
        <p v-if="c.best" class="choice__best small"><span class="muted">Best for:</span> {{ c.best }}</p>
      </section>
    </div>
    <p v-if="topic.note" class="small muted">{{ topic.note }}</p>
  </div>
</template>
