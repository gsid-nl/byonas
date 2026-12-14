<script setup lang="ts" generic="T extends string">
import type { Component } from 'vue'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'

// A choice of a few options side by side, one always chosen. An option can be
// an icon only (its label then is the tooltip), and can carry a count.
export interface SegmentedOption<V extends string> {
  value: V
  label: string
  icon?: Component
  count?: number
  iconOnly?: boolean
}

defineProps<{ options: SegmentedOption<T>[] }>()
const model = defineModel<T>({ required: true })

// A click on the chosen one would clear the choice: keep it.
function pick(v: unknown) {
  if (v) model.value = v as T
}
</script>

<template>
  <ToggleGroup type="single" size="sm" :model-value="model" class="flex-wrap rounded-lg border bg-muted p-0.5" @update:model-value="pick">
    <ToggleGroupItem
      v-for="o in options"
      :key="o.value"
      :value="o.value"
      :title="o.iconOnly ? o.label : undefined"
      :aria-label="o.iconOnly ? o.label : undefined"
      class="rounded-md! text-xs font-semibold text-muted-foreground data-[state=on]:bg-card data-[state=on]:text-foreground data-[state=on]:shadow-sm"
    >
      <component :is="o.icon" v-if="o.icon" aria-hidden="true" />
      <template v-if="!o.iconOnly">{{ o.label }}</template>
      <span v-if="o.count !== undefined" class="font-normal text-muted-foreground tabular-nums">{{ o.count }}</span>
    </ToggleGroupItem>
  </ToggleGroup>
</template>
