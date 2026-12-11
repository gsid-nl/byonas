<script setup lang="ts">
import Icon, { type IconName } from './Icon.vue'
import { theme, type Theme } from './theme'

const options: { value: Theme; icon: IconName; label: string }[] = [
  { value: 'light', icon: 'sun', label: 'Light' },
  { value: 'auto', icon: 'monitor', label: 'As the system' },
  { value: 'dark', icon: 'moon', label: 'Dark' },
]
</script>

<template>
  <div class="segmented" role="group" aria-label="Theme">
    <button
      v-for="o in options"
      :key="o.value"
      type="button"
      :title="o.label"
      :aria-pressed="theme === o.value"
      @click="theme = o.value"
    >
      <Icon :name="o.icon" />
      <span class="sr-only">{{ o.label }}</span>
    </button>
  </div>
</template>
