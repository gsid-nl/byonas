<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { setPoolSetting, Unauthorized, type PoolSetting, type ZPool } from './api'
import { Switch } from '@/components/ui/switch'

// The pool properties a NAS owner may want to change, each with what it
// does. autotrim only shows for a pool with SSDs, or when it is on.
const props = defineProps<{ pool: ZPool; ssd: boolean }>()
const emit = defineEmits<{ changed: []; unauthorized: [] }>()

const SETTINGS: { key: PoolSetting; label: string; help: string }[] = [
  {
    key: 'autotrim',
    label: 'Trim at once',
    help: 'Tells the SSDs about blocks as ZFS frees them, not only on the TRIM schedule. Keep the schedule too: this skips small ranges.',
  },
  {
    key: 'autoexpand',
    label: 'Grow with bigger disks',
    help: 'Once every disk of a mirror or RAID-Z group has been replaced by a bigger one, the pool takes the extra space by itself. Off, the space waits until you choose Use the full space.',
  },
  {
    key: 'autoreplace',
    label: 'Replace on insert',
    help: 'A new disk in the bay or port of a disk that failed or left the pool takes its place by itself: ZFS wipes it and copies the data onto it. Off, you choose the new disk on Disks. On, any disk put in that bay is wiped.',
  },
]
const settings = computed(() => SETTINGS.filter((s) => s.key !== 'autotrim' || props.ssd || props.pool.autotrim))

// What was chosen, shown until the pool says so too.
const want = ref<Partial<Record<PoolSetting, boolean>>>({})
const saving = ref<PoolSetting | null>(null)
const error = ref('')
const shown = (k: PoolSetting) => want.value[k] ?? props.pool[k]

watch(
  () => props.pool,
  (p) => {
    for (const k of Object.keys(want.value) as PoolSetting[]) if (p[k] === want.value[k] && saving.value !== k) delete want.value[k]
  },
)

async function set(k: PoolSetting, on: boolean) {
  saving.value = k
  error.value = ''
  want.value[k] = on
  try {
    await setPoolSetting(props.pool.name, k, on)
    emit('changed')
  } catch (e) {
    delete want.value[k]
    if (e instanceof Unauthorized) emit('unauthorized')
    else error.value = (e as Error).message
  } finally {
    saving.value = null
  }
}
</script>

<template>
  <div class="grid gap-3">
    <div v-for="s in settings" :key="s.key" class="grid gap-1">
      <label class="flex items-center gap-3 text-sm font-medium">
        <Switch
          :model-value="shown(s.key)"
          :disabled="saving !== null"
          :aria-label="`${s.label} (${s.key}) on ${pool.name}`"
          @update:model-value="(v: boolean) => set(s.key, v)"
        />
        {{ s.label }} <span class="font-mono text-xs font-normal text-muted-foreground">{{ s.key }}</span>
      </label>
      <p class="text-sm text-muted-foreground">{{ s.help }}</p>
    </div>
    <p v-if="error" class="text-sm text-bad">{{ error }}</p>
  </div>
</template>
