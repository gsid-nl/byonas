<script setup lang="ts">
import { Checkbox } from '@/components/ui/checkbox'

// A checkbox that puts its value in a list, or takes it out: the shadcn
// checkbox only knows on and off.
const props = defineProps<{ value: string; disabled?: boolean }>()
const model = defineModel<string[]>({ required: true })

function set(on: boolean | 'indeterminate') {
  const rest = model.value.filter((v) => v !== props.value)
  model.value = on === true ? [...rest, props.value] : rest
}
</script>

<template>
  <Checkbox :model-value="model.includes(value)" :disabled="disabled" @update:model-value="set" />
</template>
