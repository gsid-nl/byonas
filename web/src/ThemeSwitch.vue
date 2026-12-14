<script setup lang="ts">
import type { Component } from 'vue'
import { Monitor, Moon, Sun } from '@lucide/vue'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { theme, type Theme } from './theme'

const options: { value: Theme; icon: Component; label: string }[] = [
  { value: 'light', icon: Sun, label: 'Light' },
  { value: 'auto', icon: Monitor, label: 'As the system' },
  { value: 'dark', icon: Moon, label: 'Dark' },
]

// A click on the chosen one would clear the choice: keep it.
function pick(v: unknown) {
  if (v) theme.value = v as Theme
}
</script>

<template>
  <ToggleGroup type="single" size="sm" :model-value="theme" class="rounded-lg border bg-muted p-0.5" aria-label="Theme" @update:model-value="pick">
    <ToggleGroupItem
      v-for="o in options"
      :key="o.value"
      :value="o.value"
      :title="o.label"
      :aria-label="o.label"
      class="rounded-md! text-muted-foreground data-[state=on]:bg-card data-[state=on]:text-foreground data-[state=on]:shadow-sm"
    >
      <component :is="o.icon" aria-hidden="true" />
    </ToggleGroupItem>
  </ToggleGroup>
</template>
