<script setup lang="ts">
import type { Disk, Vdev } from './api'
import { diskOf, gone, identity } from './pooldisks'
import { Button } from '@/components/ui/button'
import StateBadge from './components/StateBadge.vue'

// A pool's layout: groups (mirror, raidz) with their disks, and per disk its
// state and error counters. Rendered recursively. A disk that is in trouble
// is named by model and serial number, so that the right one is pulled out;
// the disks in replace (by guid) get a Replace button.
defineProps<{ vdevs: Vdev[]; depth?: number; disks?: Disk[]; replace?: string[] }>()
const emit = defineEmits<{ replace: [v: Vdev] }>()

const errors = (v: Vdev) => v.read_errors + v.write_errors + v.checksum_errors
const groupName = (v: Vdev) => (['logs', 'cache', 'spares'].includes(v.type) ? v.type : v.name)
// zpool names a disk that is gone by its guid: the path it had says more.
const leafName = (v: Vdev) => (v.path && v.name === v.guid ? v.path.split('/').pop() : groupName(v))
const trouble = (v: Vdev) => !v.children?.length && (gone(v) || errors(v) > 0)
</script>

<template>
  <ul :class="['grid gap-1.5', { 'mt-1.5 ml-1.5 border-l pl-4': depth }]">
    <li v-for="v in vdevs" :key="v.guid ?? v.name">
      <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span class="font-mono text-sm break-all">{{ leafName(v) }}</span>
        <span v-if="diskOf(v, disks)" class="text-sm text-muted-foreground">= disk {{ diskOf(v, disks)?.name }}</span>
        <span v-else-if="v.type === 'file'" class="text-sm text-muted-foreground">= a file, not a disk</span>
        <span v-else-if="!v.children?.length && gone(v)" class="text-sm text-muted-foreground">= not connected</span>
        <StateBadge v-if="v.state" :kind="v.state === 'ONLINE' ? 'ok' : 'bad'">{{ v.state }}</StateBadge>
        <span v-if="errors(v)" class="text-sm font-semibold text-bad">
          {{ v.read_errors }} read, {{ v.write_errors }} write, {{ v.checksum_errors }} checksum errors
        </span>
        <Button v-if="v.guid && replace?.includes(v.guid)" variant="ghost" size="sm" class="ml-auto" @click="emit('replace', v)">Replace…</Button>
      </span>
      <span v-if="trouble(v) && identity(v, disks)" class="text-sm">{{ identity(v, disks) }}</span>
      <VdevTree
        v-if="v.children?.length"
        :vdevs="v.children"
        :depth="(depth ?? 0) + 1"
        :disks="disks"
        :replace="replace"
        @replace="(c) => emit('replace', c)"
      />
    </li>
  </ul>
</template>
