<script setup lang="ts">
import type { Disk } from './api'
import { bytes, diskKind } from './format'
import { Checkbox } from '@/components/ui/checkbox'
import HelpSection from './HelpSection.vue'

// The free disks to choose from: nothing uses them, not even an exported
// pool. byonasd checks that again before it touches one.
defineProps<{ disks: Disk[]; max?: number }>()
const model = defineModel<string[]>({ required: true })
</script>

<template>
  <HelpSection title="Disks">
    <fieldset class="grid gap-2">
      <legend class="mb-2 text-sm font-medium">Disks</legend>
      <div v-if="disks.length" class="grid gap-2">
        <label
          v-for="d in disks"
          :key="d.name"
          class="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border px-3 py-2.5 text-sm hover:border-primary/60 has-checked:border-primary has-checked:bg-accent has-disabled:cursor-not-allowed has-disabled:opacity-55"
        >
          <Checkbox
            :model-value="model.includes(d.name)"
            :disabled="max !== undefined && model.length >= max && !model.includes(d.name)"
            @update:model-value="(on) => (model = on ? [...model, d.name] : model.filter((n) => n !== d.name))"
          />
          <strong class="font-mono">{{ d.name }}</strong>
          <span>{{ bytes(d.size) }} {{ diskKind(d) }}</span>
          <span class="text-xs text-muted-foreground">{{ d.model }}<template v-if="d.serial">, {{ d.serial }}</template></span>
          <span v-if="d.partitions" class="text-xs text-primary">{{ d.partitions }} old partitions, erased</span>
        </label>
      </div>
      <p v-else class="text-muted-foreground">No free disks: every disk is in use.</p>
    </fieldset>
    <template #help>
      <p>Only free disks are listed: no pool (also not an exported or destroyed one), array, file system, mount or swap on the disk or its partitions.</p>
      <p>Everything on the disks you pick is erased, old partition tables included.</p>
      <p class="text-muted-foreground">In a mirror or RAID-Z every disk counts as large as the smallest one: mix sizes only when you plan to replace the small ones.</p>
    </template>
  </HelpSection>
</template>
