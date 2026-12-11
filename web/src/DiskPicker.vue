<script setup lang="ts">
import type { Disk } from './api'
import { bytes, diskKind } from './format'

// The free disks to choose from: nothing uses them, not even an exported
// pool. byonasd checks that again before it touches one.
defineProps<{ disks: Disk[]; max?: number }>()
const model = defineModel<string[]>({ required: true })
</script>

<template>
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
    <p v-else class="muted">No free disks: every disk is in use. A disk is free when it holds no pool, array, file system or swap.</p>
  </fieldset>
</template>
