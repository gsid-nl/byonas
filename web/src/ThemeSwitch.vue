<script setup lang="ts">
import { Monitor, Moon, Sun } from '@lucide/vue'
import Segmented from './components/Segmented.vue'
import { theme } from './theme'
</script>

<template>
  <Segmented
    v-model="theme"
    class="w-fit"
    aria-label="Theme"
    :options="[
      { value: 'light', label: 'Light', icon: Sun, iconOnly: true },
      { value: 'auto', label: 'As the system', icon: Monitor, iconOnly: true },
      { value: 'dark', label: 'Dark', icon: Moon, iconOnly: true },
    ]"
  />
</template>
