<script setup lang="ts">
import type { Disk, Vdev, ZPool } from './api'
import { diskOf, gone, identity, removeHow } from './pooldisks'
import { go } from './nav'
import { Button } from '@/components/ui/button'
import StateBadge from './components/StateBadge.vue'

// A pool's layout: groups (mirror, raidz) with their disks, and per disk its
// state and error counters. Rendered recursively. Each disk is named as
// people know it: its kernel name while connected, and its model and serial
// number, so that the right one is pulled out; never only by the partuuid
// or guid zpool has for it. A disk in trouble points to Disks, where it is
// replaced. With the pool given, what can leave it offers Remove.
const props = defineProps<{ vdevs: Vdev[]; depth?: number; disks?: Disk[]; pool?: ZPool }>()
const emit = defineEmits<{ remove: [v: Vdev] }>()
const removable = (v: Vdev) => !!props.pool && !!removeHow(props.pool, v.guid)

const errors = (v: Vdev) => v.read_errors + v.write_errors + v.checksum_errors
const groupName = (v: Vdev) => (['logs', 'cache', 'spares'].includes(v.type) ? v.type : v.name)
const pathName = (v: Vdev) => (v.path ?? v.name).split('/').pop() ?? v.name
const trouble = (v: Vdev) => !v.children?.length && (gone(v) || errors(v) > 0)
</script>

<template>
  <!-- The disks of one group share columns (name, maker and serial, state),
       so their states line up; a group has its state right after its name. -->
  <ul :class="['grid grid-cols-[auto_auto_auto_1fr] items-center gap-x-2 gap-y-1.5', { 'mt-1.5 ml-1.5 border-l pl-4': depth }]">
    <li v-for="v in vdevs" :key="v.guid ?? v.name" :class="['col-span-full', { 'grid grid-cols-subgrid items-center': !v.children?.length }]">
      <template v-if="v.children?.length">
        <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span class="font-mono text-sm">{{ groupName(v) }}</span>
          <StateBadge v-if="v.state" :kind="v.state === 'ONLINE' ? 'ok' : 'bad'">{{ v.state }}</StateBadge>
          <span v-if="errors(v)" class="text-sm font-semibold text-bad">
            {{ v.read_errors }} read, {{ v.write_errors }} write, {{ v.checksum_errors }} checksum errors
          </span>
          <StateBadge v-if="v.removing" kind="warn">LEAVING</StateBadge>
          <span class="ml-auto flex gap-1">
            <Button v-if="removable(v)" variant="ghost" size="sm" @click="emit('remove', v)">Remove…</Button>
          </span>
        </span>
        <VdevTree :vdevs="v.children" :depth="(depth ?? 0) + 1" :disks="disks" :pool="pool" @remove="(c) => emit('remove', c)" />
      </template>
      <template v-else>
        <template v-if="diskOf(v, disks)">
          <span class="font-mono text-sm" :title="pathName(v)">{{ diskOf(v, disks)?.name }}</span>
          <span class="text-sm text-muted-foreground">{{ identity(v, disks) }}</span>
        </template>
        <template v-else-if="v.type === 'file'">
          <span class="font-mono text-sm break-all">{{ v.path ?? v.name }}</span>
          <span class="text-sm text-muted-foreground">a file, not a disk</span>
        </template>
        <template v-else>
          <span class="text-sm" :title="pathName(v)">{{ identity(v, disks) || pathName(v) }}</span>
          <span class="text-sm text-muted-foreground">{{ gone(v) ? 'not connected' : '' }}</span>
        </template>
        <span><StateBadge v-if="v.state" :kind="v.state === 'ONLINE' ? 'ok' : 'bad'">{{ v.state }}</StateBadge></span>
        <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span v-if="errors(v)" class="text-sm font-semibold text-bad">
            {{ v.read_errors }} read, {{ v.write_errors }} write, {{ v.checksum_errors }} checksum errors
          </span>
          <StateBadge v-if="v.removing" kind="warn">LEAVING</StateBadge>
          <span class="ml-auto flex gap-1">
            <Button v-if="trouble(v)" variant="ghost" size="sm" @click="go('disks')">Replace on Disks</Button>
            <Button v-if="removable(v)" variant="ghost" size="sm" @click="emit('remove', v)">Remove…</Button>
          </span>
        </span>
      </template>
    </li>
  </ul>
</template>
