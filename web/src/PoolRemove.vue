<script setup lang="ts">
import { computed, ref } from 'vue'
import { removeFromPool, Unauthorized, type Disk, type Vdev, type ZPool } from './api'
import { bytes } from './format'
import { diskOf, identity, parentName, removeHow, siblings } from './pooldisks'
import { Button } from '@/components/ui/button'
import Notice from './components/Notice.vue'

// Taking a disk or group out of a pool, with what that costs before it is
// done. byonasd decides again how it goes, and refuses what cannot.
const props = defineProps<{ pool: ZPool; vdev: Vdev; disks: Disk[] }>()
const emit = defineEmits<{ done: []; cancel: []; unauthorized: [] }>()

const how = computed(() => removeHow(props.pool, props.vdev.guid))
const leaf = computed(() => !props.vdev.children?.length)

// A disk by its kernel name and identity, a group by its name.
function nameOf(v: Vdev): string {
  if (v.children?.length) return v.name
  const d = diskOf(v, props.disks)
  const id = identity(v, props.disks)
  const base = d?.name ?? (v.path ?? v.name).split('/').pop() ?? v.name
  return id ? `${base} (${id})` : base
}
const name = computed(() => nameOf(props.vdev))
const short = computed(() => (leaf.value ? (diskOf(props.vdev, props.disks)?.name ?? 'the disk') : props.vdev.name))
const parent = computed(() => parentName(props.pool, props.vdev.guid ?? ''))

// The special group it is in, if any: cache, logs or spares.
const within = (v: Vdev, guid?: string): boolean => v.guid === guid || (v.children ?? []).some((c) => within(c, guid))
const role = computed(() => props.pool.vdevs.find((v) => ['cache', 'logs', 'spares'].includes(v.type) && within(v, props.vdev.guid))?.type ?? '')
const others = computed(() => siblings(props.pool, props.vdev.guid ?? '').filter((c) => c.state === 'ONLINE'))

const busy = ref(false)
const error = ref('')

async function apply() {
  busy.value = true
  error.value = ''
  try {
    await removeFromPool(props.pool.name, props.vdev.guid!)
    emit('done')
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="grid gap-3 rounded-lg border bg-muted/30 p-4">
    <p class="font-medium">Take {{ name }} out of {{ pool.name }}</p>

    <template v-if="how === 'detach'">
      <p v-if="others.length > 1">
        {{ short }} leaves {{ parent }}. The other {{ others.length }} disks keep all the data, so {{ parent }} still survives a failed disk.
      </p>
      <Notice v-else kind="warn">
        {{ short }} leaves {{ parent }}, and {{ nameOf(others[0]) }} then holds the only copy of what is on it: if that disk fails, the pool loses data.
        Add disks makes it a mirror again.
      </Notice>
    </template>
    <p v-else-if="how === 'remove' && role === 'cache'">
      The cache only holds copies of what is in the pool, so nothing is lost. What it sped up is read from the disks again.
    </p>
    <p v-else-if="how === 'remove' && role === 'logs'">
      ZFS first writes what is still in the log to the pool. Synchronous writes, such as those of NFS, databases and virtual machines, then wait for the
      disks again.
    </p>
    <p v-else-if="how === 'remove' && role === 'spares'">Without this spare, a disk that fails waits for you to replace it.</p>
    <template v-else-if="how === 'evacuate'">
      <p>
        ZFS first copies the {{ bytes(vdev.alloc ?? 0) }} on {{ vdev.name }} to the rest of the pool, which needs that much free space there. The pool stays
        in use meanwhile; this card shows how far it is, and the copying can be stopped.
      </p>
      <p class="text-sm text-muted-foreground">
        ZFS keeps a small table of where the data went, in memory and on the pool, for good. It is why a pool with RAID-Z cannot do this.
      </p>
    </template>
    <p v-else>{{ short }} cannot leave {{ pool.name }} now.</p>

    <p v-if="how" class="text-sm text-muted-foreground">
      {{ leaf ? short : `The disks of ${vdev.name}` }} {{ leaf ? 'is' : 'are' }} free afterwards, on Disks.
    </p>
    <p v-if="error" class="text-sm text-bad">{{ error }}</p>
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="ghost" @click="emit('cancel')">Cancel</Button>
      <Button v-if="how" variant="destructive" :disabled="busy" @click="apply">{{ busy ? 'Working…' : `Take ${short} out` }}</Button>
    </div>
  </div>
</template>
