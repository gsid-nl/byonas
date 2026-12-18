<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { expandPool, setPoolSetting, Unauthorized, type Disk, type PoolSchedule as Schedule, type ZPool } from './api'
import { bytes } from './format'
import { findVdev, removeHow } from './pooldisks'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import EditDialog from './EditDialog.vue'
import PoolSchedule from './PoolSchedule.vue'
import PoolRemove from './PoolRemove.vue'
import VdevTree from './VdevTree.vue'

// A pool's settings, in a dialog of their own: how often it is scrubbed and
// trimmed, autotrim, the space bigger disks left unused, and taking a disk
// or group out of it. The pool comes from the page, which reads it every
// 5 s, so a change shows here as it lands.
const props = defineProps<{ pool: ZPool; schedule?: Schedule; disks: Disk[] }>()
const emit = defineEmits<{ close: []; changed: []; scheduled: []; unauthorized: [] }>()

const error = ref('')
function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

// autotrim: shown for a pool with SSDs, or when it is on. What was chosen
// shows until the pool says so too.
const showTrim = computed(() => !!props.schedule?.ssd || props.pool.autotrim)
const wantTrim = ref<boolean | null>(null)
const savingTrim = ref(false)
watch(
  () => props.pool.autotrim,
  (v) => {
    if (!savingTrim.value && v === wantTrim.value) wantTrim.value = null
  },
)
async function setTrim(on: boolean) {
  savingTrim.value = true
  error.value = ''
  wantTrim.value = on
  try {
    await setPoolSetting(props.pool.name, 'autotrim', on)
    emit('changed')
  } catch (e) {
    wantTrim.value = null
    fail(e)
  } finally {
    savingTrim.value = false
  }
}

const expanding = ref(false)
async function expand() {
  expanding.value = true
  error.value = ''
  try {
    await expandPool(props.pool.name)
    emit('changed')
  } catch (e) {
    fail(e)
  } finally {
    expanding.value = false
  }
}

// The disk or group chosen to leave the pool.
const removing = ref('')
const leaving = computed(() => (removing.value ? findVdev(props.pool, removing.value) : undefined))
const anyRemovable = computed(() => {
  const walk = (vs: typeof props.pool.vdevs): boolean => vs.some((v) => !!removeHow(props.pool, v.guid) || walk(v.children ?? []))
  return walk(props.pool.vdevs)
})
function removed() {
  removing.value = ''
  emit('changed')
}
</script>

<template>
  <EditDialog :title="`Settings of ${pool.name}`" narrow @close="emit('close')">
    <div class="grid gap-6 p-5">
      <section v-if="schedule" class="grid gap-3">
        <h3 class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Scrub and TRIM</h3>
        <PoolSchedule :schedule="schedule" @changed="emit('scheduled')" @unauthorized="emit('unauthorized')" />
        <div v-if="showTrim" class="grid gap-1">
          <label class="flex items-center gap-3 text-sm font-medium">
            <Switch
              :model-value="wantTrim ?? pool.autotrim"
              :disabled="savingTrim"
              :aria-label="`Trim at once (autotrim) on ${pool.name}`"
              @update:model-value="(v: boolean) => setTrim(v)"
            />
            Trim at once <span class="font-mono text-xs font-normal text-muted-foreground">autotrim</span>
          </label>
          <p class="text-sm text-muted-foreground">
            Tells the SSDs about blocks as ZFS frees them, not only on the TRIM schedule. Keep the schedule too: this skips small ranges.
          </p>
        </div>
      </section>

      <section v-if="pool.expandsize > 0" class="grid gap-2">
        <h3 class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Space</h3>
        <div class="flex flex-wrap items-center justify-between gap-3">
          <span>The disks have {{ bytes(pool.expandsize) }} more than the pool uses: bigger disks took the place of smaller ones.</span>
          <Button size="sm" :disabled="expanding" @click="expand">Use the full space</Button>
        </div>
      </section>

      <section class="grid gap-2">
        <h3 class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Take a disk out</h3>
        <p class="text-sm text-muted-foreground">
          <template v-if="anyRemovable">
            Remove… shows on what can leave the pool: a disk of a mirror while another one keeps the data, a cache, log or spare disk, or a data mirror
            or disk when the rest of the pool can take its data.
          </template>
          <template v-else>Nothing can leave {{ pool.name }} now: ZFS cannot take a disk out of a RAID-Z group, nor the last group with the data.</template>
        </p>
        <VdevTree :vdevs="pool.vdevs" :disks="disks" :pool="pool" @remove="(v) => (removing = v.guid ?? '')" />
        <PoolRemove
          v-if="leaving"
          :key="removing"
          :pool="pool"
          :vdev="leaving"
          :disks="disks"
          @done="removed"
          @cancel="removing = ''"
          @unauthorized="emit('unauthorized')"
        />
      </section>

      <p v-if="error" class="text-sm text-bad">{{ error }}</p>
    </div>
  </EditDialog>
</template>
