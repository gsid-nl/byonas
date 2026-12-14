<script setup lang="ts">
import { Check, Plus } from '@lucide/vue'
import { Button } from '@/components/ui/button'

// What an image's documentation lists for one part of the compose form
// (its ports, folders or variables), beside the form: each with what it is
// for, and Add for one the form does not have yet.
export interface DocItem {
  label: string
  desc?: string
  optional?: boolean
  used: boolean
}
defineProps<{ title: string; items: DocItem[] }>()
const emit = defineEmits<{ add: [i: number] }>()
</script>

<template>
  <div v-if="items.length" class="grid gap-2.5 border-t pt-3">
    <p class="font-medium">{{ title }}</p>
    <ul class="grid gap-2.5">
      <li v-for="(it, i) in items" :key="it.label" class="grid gap-0.5">
        <div class="flex flex-wrap items-center gap-x-2">
          <span class="font-mono break-all">{{ it.label }}</span>
          <span v-if="it.optional" class="text-xs text-muted-foreground">optional</span>
          <span v-if="it.used" class="ml-auto flex items-center gap-1 text-xs text-ok"><Check class="size-3.5" aria-hidden="true" />in the form</span>
          <Button v-else variant="outline" size="sm" class="ml-auto h-7" type="button" :aria-label="`Add ${it.label}`" @click="emit('add', i)"><Plus />Add</Button>
        </div>
        <p v-if="it.desc" class="text-muted-foreground">{{ it.desc }}</p>
      </li>
    </ul>
  </div>
</template>
