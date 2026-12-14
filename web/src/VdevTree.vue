<script setup lang="ts">
import type { Disk, Vdev } from './api'
import StateBadge from './components/StateBadge.vue'

// A pool's layout: groups (mirror, raidz) with their disks, and per disk its
// state and error counters. Rendered recursively.
const props = defineProps<{ vdevs: Vdev[]; depth?: number; disks?: Disk[] }>()

// diskOf finds the disk a leaf sits on: zpool names it by its stable id
// (ata-..., nvme-..., with -partN when it is a partition) or by its kernel
// name (sda, sda1).
function diskOf(v: Vdev): Disk | undefined {
  if (v.children?.length) return undefined
  const base = (v.path ?? v.name).split('/').pop() ?? ''
  const id = base.replace(/-part\d+$/, '')
  return props.disks?.find((d) => d.id === id || d.name === base || d.used_by.some((u) => u.device === base))
}

const errors = (v: Vdev) => v.read_errors + v.write_errors + v.checksum_errors
const groupName = (v: Vdev) => (['logs', 'cache', 'spares'].includes(v.type) ? v.type : v.name)
</script>

<template>
  <ul :class="['grid gap-1.5', { 'mt-1.5 ml-1.5 border-l pl-4': depth }]">
    <li v-for="v in vdevs" :key="v.name">
      <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span class="font-mono text-sm break-all">{{ groupName(v) }}</span>
        <span v-if="diskOf(v)" class="text-sm text-muted-foreground">= disk {{ diskOf(v)?.name }}</span>
        <span v-else-if="v.type === 'file'" class="text-sm text-muted-foreground">= a file, not a disk</span>
        <StateBadge v-if="v.state" :kind="v.state === 'ONLINE' ? 'ok' : 'bad'">{{ v.state }}</StateBadge>
        <span v-if="errors(v)" class="text-sm font-semibold text-bad">
          {{ v.read_errors }} read, {{ v.write_errors }} write, {{ v.checksum_errors }} checksum errors
        </span>
      </span>
      <VdevTree v-if="v.children?.length" :vdevs="v.children" :depth="(depth ?? 0) + 1" :disks="disks" />
    </li>
  </ul>
</template>
