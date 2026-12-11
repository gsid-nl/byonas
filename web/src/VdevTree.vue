<script setup lang="ts">
import type { Vdev } from './api'

// A pool's layout: groups (mirror, raidz) with their disks, and per disk its
// state and error counters. Rendered recursively.
defineProps<{ vdevs: Vdev[]; depth?: number }>()

const errors = (v: Vdev) => v.read_errors + v.write_errors + v.checksum_errors
const groupName = (v: Vdev) => (['logs', 'cache', 'spares'].includes(v.type) ? v.type : v.name)
</script>

<template>
  <ul class="vdevs" :class="{ 'vdevs--nested': depth }">
    <li v-for="v in vdevs" :key="v.name">
      <span class="vdev">
        <span class="vdev__name">{{ groupName(v) }}</span>
        <span v-if="v.state" :class="['badge', v.state === 'ONLINE' ? 'ok' : 'bad']">{{ v.state }}</span>
        <span v-if="errors(v)" class="vdev__errors">
          {{ v.read_errors }} read, {{ v.write_errors }} write, {{ v.checksum_errors }} checksum errors
        </span>
      </span>
      <VdevTree v-if="v.children?.length" :vdevs="v.children" :depth="(depth ?? 0) + 1" />
    </li>
  </ul>
</template>
