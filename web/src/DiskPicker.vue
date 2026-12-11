<script setup lang="ts">
import type { Disk } from './api'
import { bytes, diskKind } from './format'
import HelpSection from './HelpSection.vue'

// The free disks to choose from: nothing uses them, not even an exported
// pool. byonasd checks that again before it touches one.
defineProps<{ disks: Disk[]; max?: number }>()
const model = defineModel<string[]>({ required: true })
</script>

<template>
  <HelpSection title="Disks">
  <fieldset class="picker">
    <legend>Disks</legend>
    <div v-if="disks.length" class="disk-pick">
      <label v-for="d in disks" :key="d.name">
        <input
          v-model="model"
          type="checkbox"
          :value="d.name"
          :disabled="max !== undefined && model.length >= max && !model.includes(d.name)"
        />
        <strong>{{ d.name }}</strong>
        <span>{{ bytes(d.size) }} {{ diskKind(d) }}</span>
        <span class="muted small">{{ d.model }}<template v-if="d.serial">, {{ d.serial }}</template></span>
        <span v-if="d.partitions" class="small accent-text">{{ d.partitions }} old partitions, erased</span>
      </label>
    </div>
    <p v-else class="muted">No free disks: every disk is in use.</p>
  </fieldset>
    <template #help>
      <p>Only free disks are listed: no pool (also not an exported or destroyed one), array, file system, mount or swap on the disk or its partitions.</p>
      <p>Everything on the disks you pick is erased, old partition tables included.</p>
      <p class="muted">In a mirror or RAID-Z every disk counts as large as the smallest one: mix sizes only when you plan to replace the small ones.</p>
    </template>
  </HelpSection>
</template>
